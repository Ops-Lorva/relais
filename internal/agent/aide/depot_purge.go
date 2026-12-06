package aide

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// purger retire de DossierDepots ce qui ne doit plus rester sur la carte :
// .envoyes/ des versions précédentes, dépôts refusés et réceptions
// interrompues de plus de GardeDepotRefuse, dossiers d'exécution sans
// dépôt en attente. Un dépôt en attente n'est jamais retiré, quel que
// soit son âge. Rien que des fichiers réguliers, par os.Root : aucun
// lien suivi, rien hors de DossierDepots.
func (s *Service) purger(maintenant time.Time) {
	s.depots.Lock()
	defer s.depots.Unlock()
	s.purgerTenu(maintenant, "")
}

// purgerTenu est purger, s.depots tenu ; seul non vide : cette exécution
// seulement.
func (s *Service) purgerTenu(maintenant time.Time, seul string) {
	racine, err := os.OpenRoot(filepath.Join(s.c.Dossier, DossierDepots))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		journaliser("purge des dépôts : %v", err)
		return
	}
	defer racine.Close()
	ids := []string{seul}
	if seul == "" {
		ids = nil
		l, err := lireDossier(racine, ".")
		if err != nil {
			journaliser("purge des dépôts : %v", err)
			return
		}
		for _, e := range l {
			ids = append(ids, e.Name())
		}
	}
	for _, id := range ids {
		if !agentproto.IDExecutionValide(id) {
			continue
		}
		if err := purgerExecution(racine, id, maintenant); err != nil {
			journaliser("purge des dépôts de %s : %v", id, err)
		}
	}
}

// purgerExecution purge le dossier id de racine (purger).
func purgerExecution(racine *os.Root, id string, maintenant time.Time) error {
	if st, err := racine.Lstat(id); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !st.IsDir() {
		return nil
	}
	r, err := racine.OpenRoot(id)
	if err != nil {
		return err
	}
	defer r.Close()
	vieux := func(e fs.DirEntry) bool {
		st, err := e.Info()
		return err == nil && maintenant.Sub(st.ModTime()) >= GardeDepotRefuse
	}
	l, err := lireDossier(r, ".")
	if err != nil {
		return err
	}
	for _, e := range l {
		switch nom := e.Name(); {
		case nom == dossierEnvoyes:
			viderSous(r, nom, func(fs.DirEntry) bool { return true })
		case nom == dossierRefuses:
			viderSous(r, nom, func(e fs.DirEntry) bool { return !strings.HasPrefix(e.Name(), prefixeType) && vieux(e) })
		case strings.HasPrefix(nom, prefixeRecu) && e.Type().IsRegular() && vieux(e):
			retirer(r, nom)
		}
	}
	// Plus que la destination et des types sans fichier : rien n'attend,
	// le dossier part.
	if l, err = lireDossier(r, "."); err != nil {
		return err
	}
	noms := map[string]bool{}
	for _, e := range l {
		noms[e.Name()] = true
	}
	for _, e := range l {
		nom := e.Name()
		reste := !e.Type().IsRegular()
		if t, ok := strings.CutPrefix(nom, prefixeType); ok {
			reste = reste || noms[t] || noms[prefixeRecu+t]
		} else if nom != fichierDestination {
			reste = true
		}
		if reste {
			return nil
		}
	}
	for _, e := range l {
		retirer(r, e.Name())
	}
	if err := racine.Remove(id); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// viderSous retire de r/d (un vrai dossier, pas un lien) les fichiers
// réguliers que retenir désigne, puis les types restés sans fichier, puis
// d s'il est vide.
func viderSous(r *os.Root, d string, retenir func(fs.DirEntry) bool) {
	if st, err := r.Lstat(d); err != nil || !st.IsDir() {
		return
	}
	sous, err := r.OpenRoot(d)
	if err != nil {
		journaliser("purge des dépôts : %v", err)
		return
	}
	defer sous.Close()
	l, err := lireDossier(sous, ".")
	if err != nil {
		journaliser("purge des dépôts : %v", err)
		return
	}
	retires := map[string]bool{}
	for _, e := range l {
		if e.Type().IsRegular() && retenir(e) && retirer(sous, e.Name()) {
			retires[e.Name()] = true
		}
	}
	for _, e := range l {
		if t, ok := strings.CutPrefix(e.Name(), prefixeType); ok && e.Type().IsRegular() && !retires[e.Name()] {
			if _, err := sous.Lstat(t); errors.Is(err, os.ErrNotExist) {
				retirer(sous, e.Name())
			}
		}
	}
	sous.Close()
	r.Remove(d) // encore plein : gardé
}

// retirer supprime le fichier nom de r ; rend vrai s'il n'y est plus.
func retirer(r *os.Root, nom string) bool {
	if err := r.Remove(nom); err != nil && !errors.Is(err, os.ErrNotExist) {
		journaliser("purge des dépôts : %v", err)
		return false
	}
	return true
}

// lireDossier rend les entrées du dossier d de r.
func lireDossier(r *os.Root, d string) ([]fs.DirEntry, error) {
	f, err := r.Open(d)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}
