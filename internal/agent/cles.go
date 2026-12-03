package agent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fichierCles garde la dernière liste de clés reçue du hub (0640).
const fichierCles = "cles_ssh.json"

// UtilisateurCles est le seul compte local qui admet les clés du hub.
const UtilisateurCles = "tech"

// Cles tient les clés SSH reçues du hub (cles_ssh.json) ; hors ligne, les
// dernières reçues restent valables.
type Cles struct {
	dossier string

	mu    sync.Mutex
	liste agentproto.ClesSSH
}

// ChargerCles relit les clés enregistrées sous dossier ; liste vide s'il
// n'y en a pas.
func ChargerCles(dossier string) (*Cles, error) {
	c := &Cles{dossier: dossier}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierCles))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &c.liste); err != nil {
		return nil, err
	}
	return c, nil
}

// Gerer traite cles_ssh : enregistre la liste et répond cles_ssh.ok.
func (c *Cles) Gerer(m agentproto.Message, envoyer func(agentproto.Message) error) error {
	var l agentproto.ClesSSH
	if err := m.Lire(&l); err != nil {
		return err
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	chemin := filepath.Join(c.dossier, fichierCles)
	c.mu.Lock()
	err = agentclient.EcrireFichier(chemin, append(b, '\n'))
	if err == nil {
		err = os.Chmod(chemin, 0o640)
	}
	if err == nil {
		c.liste = l
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	ok, err := agentproto.Nouveau(agentproto.TClesSSHOK, agentproto.ClesSSHOK{Version: l.Version})
	if err != nil {
		return err
	}
	return envoyer(ok)
}

// Version rend la version de la liste.
func (c *Cles) Version() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.liste.Version
}

// Autorisees rend les lignes de clés admises pour le compte local
// utilisateur (AuthorizedKeysCommand) : seulement des clés bien formées,
// reconstruites à partir de leur type et de leur blob.
func (c *Cles) Autorisees(utilisateur string) []string {
	if utilisateur != UtilisateurCles {
		return nil
	}
	var lignes []string
	for _, k := range c.valides() {
		lignes = append(lignes, k.Ligne)
	}
	return lignes
}

// Proprietaire rend la clé d'empreinte donnée (« SHA256:… ») et son
// propriétaire.
func (c *Cles) Proprietaire(empreinte string) (agentproto.CleSSH, bool) {
	for _, k := range c.valides() {
		if k.Empreinte == empreinte {
			return k, true
		}
	}
	return agentproto.CleSSH{}, false
}

// valides rend les clés bien formées de la liste, ligne reconstruite.
func (c *Cles) valides() []agentproto.CleSSH {
	c.mu.Lock()
	defer c.mu.Unlock()
	var cles []agentproto.CleSSH
	for _, k := range c.liste.Cles {
		ligne, empreinte, ok := cleBienFormee(k.Ligne)
		if !ok || empreinte != k.Empreinte {
			continue
		}
		k.Ligne = ligne
		cles = append(cles, k)
	}
	return cles
}

// cleBienFormee lit une ligne « type blob », sans options ni commentaire,
// et rend la ligne reconstruite depuis la clé décodée et son empreinte.
// Un certificat, un type qui ne correspond pas au blob ou tout caractère
// en plus la font refuser.
func cleBienFormee(ligne string) (string, string, bool) {
	typ, blob, ok := strings.Cut(ligne, " ")
	if !ok || typ == "" || strings.ContainsAny(blob, " \t\r\n") {
		return "", "", false
	}
	brut, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return "", "", false
	}
	pub, err := ssh.ParsePublicKey(brut)
	if err != nil || pub.Type() != typ {
		return "", "", false
	}
	if _, cert := pub.(*ssh.Certificate); cert {
		return "", "", false
	}
	return pub.Type() + " " + base64.StdEncoding.EncodeToString(pub.Marshal()), ssh.FingerprintSHA256(pub), true
}
