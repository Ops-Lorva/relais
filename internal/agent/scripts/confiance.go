package scripts

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// fichierConfiance porte les clés de publication de confiance (décision
// 3), dans l'état de l'agent ; relu par « relais-agent maj appliquer ».
const fichierConfiance = "confiance.json"

// cleConfiance est une clé de publication de confiance.
type cleConfiance struct {
	ID       string `json:"id"`
	Publique string `json:"publique"`
	Acceptee int64  `json:"acceptee"`
	// Par : "premiere", "rotation:<id>" ou "technicien:<identifiant>".
	Par string `json:"par"`
	// Signature de rotation (charge relais-cle-v1, par la clé de Par) :
	// la preuve que relit l'aide root (racine.go).
	Signature string `json:"signature,omitempty"`
}

type fichierCles struct {
	Cles    []cleConfiance `json:"cles"`
	Attente []Cle          `json:"attente,omitempty"`
}

// confiance tient confiance.json : clés de confiance, clés annoncées et
// refusées en attente d'un technicien.
type confiance struct {
	chemin string
	mu     sync.Mutex
	f      fichierCles
}

func chargerConfiance(dossier string) (*confiance, error) {
	c := &confiance{chemin: filepath.Join(dossier, fichierConfiance)}
	b, err := agentclient.LireFichier(c.chemin)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &c.f); err != nil {
		return nil, fmt.Errorf("%s : %w", fichierConfiance, err)
	}
	return c, nil
}

func (c *confiance) enregistrer() error {
	b, err := json.MarshalIndent(c.f, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(c.chemin, append(b, '\n'))
}

// Empreinte rend l'empreinte affichée d'une clé publique (base64) :
// « SHA256: » et le SHA-256 de la clé brute en base64 sans remplissage.
func Empreinte(publique string) string {
	p, err := base64.StdEncoding.DecodeString(publique)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(p)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:])
}

// idDe rend l'id d'une clé publique (base64), "" si elle est mal formée.
func idDe(publique string) string {
	p, err := base64.StdEncoding.DecodeString(publique)
	if err != nil || len(p) != 32 {
		return ""
	}
	return signature.ID(p)
}

func (c *confiance) trouver(id string) (cleConfiance, bool) {
	for _, k := range c.f.Cles {
		if k.ID == id {
			return k, true
		}
	}
	return cleConfiance{}, false
}

func (c *confiance) etat(refusee string) agentproto.ConfianceEtat {
	e := agentproto.ConfianceEtat{Cles: []string{}, Refusee: refusee}
	for _, k := range c.f.Cles {
		e.Cles = append(e.Cles, k.ID)
	}
	return e
}

// recevoir traite cle_publication : clé connue, première clé, rotation
// signée par une clé de confiance ; sinon refus et mise en attente.
func (c *confiance) recevoir(cp agentproto.ClePublication, maintenant time.Time) agentproto.ConfianceEtat {
	c.mu.Lock()
	defer c.mu.Unlock()
	if idDe(cp.Publique) != cp.ID || cp.ID == "" {
		return c.etat(cp.ID)
	}
	if _, ok := c.trouver(cp.ID); ok {
		return c.etat("")
	}
	par, preuve := "", ""
	switch {
	case len(c.f.Cles) == 0:
		par = "premiere"
	case cp.SignatureRotation != "":
		if k, ok := c.trouver(cp.SigneePar); ok && signature.Verifier(k.Publique, signature.ChargeCle(cp.ID, cp.Publique), cp.SignatureRotation) {
			par, preuve = "rotation:"+k.ID, cp.SignatureRotation
		}
	}
	if par == "" {
		attendue := false
		for _, a := range c.f.Attente {
			attendue = attendue || a.ID == cp.ID
		}
		if !attendue {
			c.f.Attente = append(c.f.Attente, Cle{ID: cp.ID, Empreinte: Empreinte(cp.Publique), Publique: cp.Publique, Recue: maintenant.Unix()})
			c.enregistrer()
		}
		return c.etat(cp.ID)
	}
	c.ajouter(cleConfiance{ID: cp.ID, Publique: cp.Publique, Acceptee: maintenant.Unix(), Par: par, Signature: preuve})
	c.enregistrer()
	return c.etat("")
}

// ajouter rend k de confiance et la retire de l'attente.
func (c *confiance) ajouter(k cleConfiance) {
	c.f.Cles = append(c.f.Cles, k)
	reste := c.f.Attente[:0]
	for _, a := range c.f.Attente {
		if a.ID != k.ID {
			reste = append(reste, a)
		}
	}
	c.f.Attente = reste
}

// accepter rend de confiance la clé en attente d'empreinte (ou d'id)
// donnée, acceptée par un technicien sur le boîtier.
func (c *confiance) accepter(identifiant, empreinte string) error {
	empreinte = strings.TrimSpace(empreinte)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.f.Attente {
		if empreinte != "" && (a.Empreinte == empreinte || a.Empreinte == "SHA256:"+empreinte || a.ID == strings.ToLower(empreinte)) {
			c.ajouter(cleConfiance{ID: a.ID, Publique: a.Publique, Acceptee: time.Now().Unix(), Par: "technicien:" + identifiant})
			return c.enregistrer()
		}
	}
	return ErrInconnu
}

func (c *confiance) attente() []Cle {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Cle(nil), c.f.Attente...)
}

func (c *confiance) cles() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.etat("").Cles
}

// verifier dit si sig signe charge avec la clé de confiance cleID.
func (c *confiance) verifier(cleID string, charge []byte, sig string) bool {
	c.mu.Lock()
	k, ok := c.trouver(cleID)
	c.mu.Unlock()
	return ok && signature.Verifier(k.Publique, charge, sig)
}

// VerifierSignature vérifie sig sur charge avec la clé cleID, relue dans
// confiance.json du dossier d'état : pour « relais-agent maj appliquer »
// (root), qui ne fait pas confiance à l'agent. ErrSignature sinon.
func VerifierSignature(dossier, cleID string, charge []byte, sig string) error {
	c, err := chargerConfiance(dossier)
	if err != nil {
		return err
	}
	if !c.verifier(cleID, charge, sig) {
		return ErrSignature
	}
	return nil
}
