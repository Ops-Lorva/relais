package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ouvrirShell ouvre un flux shell et le ferme en fin de test.
func ouvrirShell(t *testing.T, f *Fournisseur, cols, lignes int) agentproto.Flux {
	t.Helper()
	fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 8, Type: agentproto.TypeShell, Cols: cols, Lignes: lignes})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fl.Close() })
	return fl
}

// lecteur accumule tout ce que rend un flux.
type lecteur struct {
	morceaux chan []byte
	fin      chan error
	tout     bytes.Buffer
}

func lire(fl io.Reader) *lecteur {
	l := &lecteur{morceaux: make(chan []byte, 64), fin: make(chan error, 1)}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := fl.Read(buf)
			if n > 0 {
				l.morceaux <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				l.fin <- err
				return
			}
		}
	}()
	return l
}

// attendre lit jusqu'à voir motif et rend tout ce qui a été lu.
func (l *lecteur) attendre(t *testing.T, motif string) string {
	t.Helper()
	limite := time.After(echeance(t))
	for !strings.Contains(l.tout.String(), motif) {
		select {
		case m := <-l.morceaux:
			l.tout.Write(m)
		case err := <-l.fin:
			t.Fatalf("fin du flux (%v) avant %q : %q", err, motif, l.tout.String())
		case <-limite:
			t.Fatalf("%q jamais lu : %q", motif, l.tout.String())
		}
	}
	return l.tout.String()
}

// commande tape une ligne et attend son marqueur de fin, dont le calcul
// n'apparaît pas dans l'écho de la ligne tapée.
func commande(t *testing.T, fl agentproto.Flux, l *lecteur, ligne string) string {
	t.Helper()
	l.tout.Reset()
	if _, err := fl.Write([]byte(ligne + "; echo FIN-$((40+2))\n")); err != nil {
		t.Fatal(err)
	}
	return l.attendre(t, "FIN-42")
}

func fournisseurShell(t *testing.T) (*Fournisseur, string) {
	t.Helper()
	etatDir := t.TempDir()
	return NouveauFournisseur(Config{Racine: t.TempDir(), DossierEtat: etatDir}, &agentclient.EtatLocal{}), etatDir
}

// TestShellPTY : le shell tourne dans un pseudo-terminal, dans le dossier
// shell/ de l'état ; la fin du processus ferme le flux (EOF, « fin du flux »).
func TestShellPTY(t *testing.T) {
	f, etatDir := fournisseurShell(t)
	fl := ouvrirShell(t, f, 80, 24)
	l := lire(fl)
	sortie := commande(t, fl, l, "tty; pwd")
	if !strings.Contains(sortie, "/dev/pts/") {
		t.Fatalf("pas de pseudo-terminal : %q", sortie)
	}
	dossier := filepath.Join(etatDir, "shell")
	if !strings.Contains(sortie, dossier) {
		t.Fatalf("dossier courant hors de %s : %q", dossier, sortie)
	}
	if st, err := os.Stat(dossier); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("dossier du shell : %v %v", st, err)
	}
	if _, err := fl.Write([]byte("exit\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-l.fin:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("fin du shell : %v", err)
		}
	case <-time.After(echeance(t)):
		t.Fatal("flux jamais fini après exit")
	}
	if r, ok := fl.(interface{ Raison() string }); ok && r.Raison() != "" {
		t.Fatalf("raison %q, « fin du flux » attendu", r.Raison())
	}
}

// TestShellEnvironnement : l'environnement est reconstruit, sans aucune
// variable du service ni jeton.
func TestShellEnvironnement(t *testing.T) {
	t.Setenv("RELAIS_AGENT_STATE_DIR", "/var/lib/relais")
	t.Setenv("RELAIS_JETON", "jeton-secret-0123")
	t.Setenv("INVOCATION_ID", "service-systemd")
	f, etatDir := fournisseurShell(t)
	fl := ouvrirShell(t, f, 80, 24)
	l := lire(fl)
	sortie := commande(t, fl, l, "env")
	for _, interdit := range []string{"RELAIS_", "jeton-secret-0123", "INVOCATION_ID"} {
		if strings.Contains(sortie, interdit) {
			t.Fatalf("%q dans l'environnement du shell : %q", interdit, sortie)
		}
	}
	for _, attendu := range []string{"HOME=" + filepath.Join(etatDir, "shell"), "TERM=xterm-256color", "USER=", "PATH=", "LANG="} {
		if !strings.Contains(sortie, attendu) {
			t.Fatalf("%q absent de l'environnement : %q", attendu, sortie)
		}
	}
}

// TestShellTaille : la taille initiale est celle de flux.ouvrir, flux.taille
// la change ; Break est sans effet.
func TestShellTaille(t *testing.T) {
	f, _ := fournisseurShell(t)
	fl := ouvrirShell(t, f, 100, 30)
	l := lire(fl)
	if s := commande(t, fl, l, "stty size"); !strings.Contains(s, "30 100") {
		t.Fatalf("taille initiale : %q", s)
	}
	if err := fl.Taille(132, 40); err != nil {
		t.Fatal(err)
	}
	if s := commande(t, fl, l, "stty size"); !strings.Contains(s, "40 132") {
		t.Fatalf("taille changée : %q", s)
	}
	if err := fl.Break(); err != nil {
		t.Fatal(err)
	}
}

// TestTroisShellsAuPlus : un quatrième shell est refusé (« trop de shells ») ;
// en fermer un libère une place.
func TestTroisShellsAuPlus(t *testing.T) {
	f, _ := fournisseurShell(t)
	var shells []agentproto.Flux
	for i := 0; i < 3; i++ {
		shells = append(shells, ouvrirShell(t, f, 80, 24))
	}
	_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeShell, Cols: 80, Lignes: 24})
	if !errors.Is(err, ErrTropDeShells) || err.Error() != "trop de shells" {
		t.Fatalf("quatrième shell : %v", err)
	}
	shells[0].Close()
	shells[0].Close() // une seconde fermeture ne libère pas une autre place
	ouvrirShell(t, f, 80, 24)
	_, err = f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeShell, Cols: 80, Lignes: 24})
	if !errors.Is(err, ErrTropDeShells) {
		t.Fatalf("place libérée deux fois : %v", err)
	}
}
