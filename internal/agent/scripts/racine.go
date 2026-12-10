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

// Root's copy of the trusted keys (racine): "relais-agent maj appliquer"
// only checks an agent package with it, never with confiance.json, which
// belongs to the relais account. It is in a root-owned folder (0755) that
// relais cannot write, in the same format (confiance.json, 0644), and
// only changes through a proven transition (docs/en/signing.md, "Box
// trust"):
//
//   - empty copy: the keys of confiance.json are taken as is (trust on
//     root's first pass);
//   - rotation: a key of confiance.json signed (relais-cle-v1) by a key
//     already in root's copy;
//   - local acceptance: AccepterRacine, as root (sudo from the tech
//     account).

// SynchroniserRacine updates root's copy in racine from confiance.json in
// the state folder, through the proven transitions only.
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
	// Rotations, along a chain: until nothing more gets in.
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

// AccepterRacine adds to root's copy the key of confiance.json (trusted
// or pending) with the given SHA256 fingerprint, compared by the person
// running the command as root; par is their account. Returns the key's
// id, ErrInconnu if no key has this fingerprint.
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
		// The fingerprint is recomputed: only relais's public key is read, and it
		// must give the typed fingerprint.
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

// ouvrirRacine loads root's copy, creating its folder (0755) if missing.
// A link, a folder owned by someone else or writable by others is
// refused.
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

// enregistrerRacine writes root's copy, readable by all (0644).
func (c *confiance) enregistrerRacine() error {
	if err := c.enregistrer(); err != nil {
		return err
	}
	return os.Chmod(c.chemin, 0o644)
}
