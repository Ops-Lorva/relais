package systeme

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fauxExecuteur records the commands and can make one fail.
type fauxExecuteur struct {
	mu      sync.Mutex
	appels  []string
	echouer map[string]error // key: the full command, arguments separated by spaces
}

func (f *fauxExecuteur) Lancer(_ context.Context, nom string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ligne := strings.Join(append([]string{nom}, args...), " ")
	f.appels = append(f.appels, ligne)
	for prefixe, err := range f.echouer {
		if strings.HasPrefix(ligne, prefixe) {
			return nil, err
		}
	}
	return nil, nil
}

func (f *fauxExecuteur) lances() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.appels...)
}

// a returns true if a command starting with prefixe was run.
func (f *fauxExecuteur) a(prefixe string) bool {
	for _, l := range f.lances() {
		if strings.HasPrefix(l, prefixe) {
			return true
		}
	}
	return false
}

func demandeType() Demande {
	return Demande{Version: 3, WebReseauClient: "technicien", Fuseau: "Europe/Paris",
		NTP: []string{"ntp.example.test", "192.0.2.123"}}
}

// nouvelleRacine: a test file system with a few time zones and the
// systemd-timesyncd unit.
func nouvelleRacine(t *testing.T) string {
	t.Helper()
	racine := nouvelleRacineSansTimesyncd(t)
	unite := filepath.Join(racine, "usr/lib/systemd/system/systemd-timesyncd.service")
	os.MkdirAll(filepath.Dir(unite), 0o755)
	os.WriteFile(unite, []byte("[Unit]\n"), 0o644)
	return racine
}

// nouvelleRacineSansTimesyncd: like nouvelleRacine, without timesyncd
// (minimal Debian).
func nouvelleRacineSansTimesyncd(t *testing.T) string {
	t.Helper()
	racine := t.TempDir()
	for _, f := range Fuseaux {
		chemin := filepath.Join(racine, "usr/share/zoneinfo", f)
		os.MkdirAll(filepath.Dir(chemin), 0o755)
		os.WriteFile(chemin, []byte("TZif"), 0o644)
	}
	return racine
}

// deposer writes the raw content of the request into a fresh state
// folder.
func deposer(t *testing.T, contenu []byte) string {
	t.Helper()
	dossier := t.TempDir()
	os.MkdirAll(filepath.Join(dossier, "systeme"), 0o700)
	if err := os.WriteFile(filepath.Join(dossier, FichierDemande), contenu, 0o600); err != nil {
		t.Fatal(err)
	}
	return dossier
}

func deposerDemande(t *testing.T, d Demande) string {
	t.Helper()
	dossier := t.TempDir()
	if err := EcrireDemande(dossier, d); err != nil {
		t.Fatal(err)
	}
	return dossier
}

// fichiers lists the files and links of racine (outside /usr: time zones
// and units), with their content.
func fichiers(t *testing.T, racine string) map[string]string {
	t.Helper()
	m := map[string]string{}
	filepath.Walk(racine, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(racine, p)
		if strings.HasPrefix(rel, "usr/") || info.IsDir() {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			cible, _ := os.Readlink(p)
			m[rel] = "-> " + cible
			return nil
		}
		b, _ := os.ReadFile(p)
		m[rel] = fmt.Sprintf("%s (%v)", b, info.Mode().Perm())
		return nil
	})
	return m
}
