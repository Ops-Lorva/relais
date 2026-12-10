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

// purger removes from DossierDepots what must no longer stay on the
// card: .envoyes/ of previous versions, refused drops and interrupted
// receptions older than GardeDepotRefuse, execution folders without a
// pending drop. A pending drop is never removed, whatever its age. Only
// regular files, through os.Root: no link followed, nothing outside
// DossierDepots.
func (s *Service) purger(maintenant time.Time) {
	s.depots.Lock()
	defer s.depots.Unlock()
	s.purgerTenu(maintenant, "")
}

// purgerTenu is purger, s.depots held; seul non-empty: this execution
// only.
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

// purgerExecution purges folder id of racine (purger).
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
	// Nothing more than the destination and types without a file: nothing
	// is waiting, the folder goes.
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

// viderSous removes from r/d (a real folder, not a link) the regular
// files that retenir designates, then the types left without a file, then
// d if it is empty.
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
	r.Remove(d) // still full: kept
}

// retirer deletes file nom from r; returns true if it is no longer there.
func retirer(r *os.Root, nom string) bool {
	if err := r.Remove(nom); err != nil && !errors.Is(err, os.ErrNotExist) {
		journaliser("purge des dépôts : %v", err)
		return false
	}
	return true
}

// lireDossier returns the entries of folder d of r.
func lireDossier(r *os.Root, d string) ([]fs.DirEntry, error) {
	f, err := r.Open(d)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}
