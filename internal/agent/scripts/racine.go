package scripts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/signature"
)

// Copie root des clés de confiance (racine) : « relais-agent maj
// appliquer » ne vérifie un paquet de l'agent qu'avec elle, jamais avec
// confiance.json, qui appartient au compte relais. Elle est dans un
// dossier à root (0755) que relais ne peut pas écrire, au même format
// (confiance.json, 0644), et ne change que par une transition prouvée
// (docs/signature.md, « Mise à jour de l'agent ») :
//
//   - copie vide : les clés de confiance.json sont prises telles quelles
//     (confiance au premier passage de root) ;
//   - rotation : une clé de confiance.json signée (relais-cle-v1) par une
//     clé déjà dans la copie root ;
//   - acceptation locale : AccepterRacine, en root (sudo du compte tech).

// SynchroniserRacine met la copie root de racine à jour depuis
// confiance.json du dossier d'état, par les seules transitions prouvées.
func SynchroniserRacine(dossier, racine string) error {
	r, err := ouvrirRacine(racine)
	if err != nil {
		return err
	}
	c, err := chargerConfiance(dossier)
	if err != nil {
		return err
	}
	avant := len(r.f.Cles)
	if avant == 0 {
		for _, k := range c.f.Cles {
			if idDe(k.Publique) == k.ID && k.ID != "" {
				if _, ok := r.trouver(k.ID); !ok {
					r.f.Cles = append(r.f.Cles, cleConfiance{ID: k.ID, Publique: k.Publique, Acceptee: time.Now().Unix(), Par: "premier-passage"})
				}
			}
		}
	}
	// Rotations, le long d'une chaîne : jusqu'à ce que plus rien n'entre.
	for ajout := true; ajout; {
		ajout = false
		for _, k := range c.f.Cles {
			if _, ok := r.trouver(k.ID); ok || idDe(k.Publique) != k.ID || k.ID == "" || k.Signature == "" {
				continue
			}
			par, ok := strings.CutPrefix(k.Par, "rotation:")
			if !ok || !r.verifier(par, signature.ChargeCle(k.ID, k.Publique), k.Signature) {
				continue
			}
			r.f.Cles = append(r.f.Cles, cleConfiance{ID: k.ID, Publique: k.Publique, Acceptee: time.Now().Unix(), Par: k.Par, Signature: k.Signature})
			ajout = true
		}
	}
	if len(r.f.Cles) == avant {
		return nil
	}
	return r.enregistrerRacine()
}

// AccepterRacine ajoute à la copie root la clé de confiance.json (de
// confiance ou en attente) d'empreinte SHA256 donnée, comparée par la
// personne qui lance la commande en root ; par est son compte. Rend l'id
// de la clé, ErrInconnu si aucune clé n'a cette empreinte.
func AccepterRacine(dossier, racine, empreinte, par string) (string, error) {
	empreinte = strings.TrimSpace(empreinte)
	if empreinte != "" && !strings.HasPrefix(empreinte, "SHA256:") {
		empreinte = "SHA256:" + empreinte
	}
	r, err := ouvrirRacine(racine)
	if err != nil {
		return "", err
	}
	c, err := chargerConfiance(dossier)
	if err != nil {
		return "", err
	}
	vues := append([]Cle(nil), c.f.Attente...)
	for _, k := range c.f.Cles {
		vues = append(vues, Cle{ID: k.ID, Publique: k.Publique})
	}
	for _, k := range vues {
		// L'empreinte est recalculée : seule la clé publique de relais est
		// lue, et elle doit donner l'empreinte tapée.
		if e := Empreinte(k.Publique); e == "" || e != empreinte || idDe(k.Publique) == "" {
			continue
		}
		id := idDe(k.Publique)
		if _, ok := r.trouver(id); ok {
			return id, nil
		}
		r.f.Cles = append(r.f.Cles, cleConfiance{ID: id, Publique: k.Publique, Acceptee: time.Now().Unix(), Par: "root:" + par})
		return id, r.enregistrerRacine()
	}
	return "", ErrInconnu
}

// ouvrirRacine charge la copie root, en créant son dossier (0755) s'il
// manque. Un lien, un dossier d'un autre propriétaire ou inscriptible par
// d'autres est refusé.
func ouvrirRacine(racine string) (*confiance, error) {
	if err := os.Mkdir(racine, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	st, err := os.Lstat(racine)
	if err != nil {
		return nil, err
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	switch {
	case !st.IsDir():
		return nil, fmt.Errorf("%s n'est pas un dossier", racine)
	case !ok || int(s.Uid) != os.Geteuid():
		return nil, fmt.Errorf("%s n'appartient pas à l'aide de mise à jour", racine)
	case st.Mode().Perm()&0o022 != 0:
		return nil, fmt.Errorf("%s est inscriptible par d'autres (%v)", racine, st.Mode().Perm())
	}
	return chargerConfiance(racine)
}

// enregistrerRacine écrit la copie root, lisible de tous (0644).
func (c *confiance) enregistrerRacine() error {
	if err := c.enregistrer(); err != nil {
		return err
	}
	return os.Chmod(c.chemin, 0o644)
}
