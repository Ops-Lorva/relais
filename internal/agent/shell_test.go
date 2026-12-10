package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ouvrirShell opens a shell stream and closes it at the end of the test.
func ouvrirShell(t *testing.T, f *Fournisseur, cols, lignes int) agentproto.Flux {
	t.Helper()
	fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 8, Type: agentproto.TypeShell, Cols: cols, Lignes: lignes})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fl.Close() })
	return fl
}

// lecteur accumulates everything a stream returns.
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

// attendre reads until it sees motif and returns everything read.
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

// commande types a line and waits for its end marker, whose computation
// does not appear in the echo of the typed line.
func commande(t *testing.T, fl agentproto.Flux, l *lecteur, ligne string) string {
	t.Helper()
	l.tout.Reset()
	if _, err := fl.Write([]byte(ligne + "; echo FIN-$((40+2))\n")); err != nil {
		t.Fatal(err)
	}
	return l.attendre(t, "FIN-42")
}

// serviceShell plays the role of relais-shell.socket: each connection to
// the socket hands over to ServirShell, in dossier (relais-shell's home).
// Returns the socket's path.
func serviceShell(t *testing.T, dossier string) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "shell.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	// The cleanup waits for the end of each shell: bash still writes
	// .bash_history into dossier after the SIGHUP, which would make the
	// removal of the TempDir fail ("directory not empty").
	var shells sync.WaitGroup
	t.Cleanup(func() {
		ln.Close()
		shells.Wait()
	})
	shells.Add(1)
	go func() {
		defer shells.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			shells.Add(1)
			go func() {
				defer shells.Done()
				ServirShell(c, dossier)
			}()
		}
	}()
	return socket
}

// fournisseurShell returns a provider whose shell goes through a test
// service, and that service's starting folder.
func fournisseurShell(t *testing.T) (*Fournisseur, string) {
	t.Helper()
	dossier := filepath.Join(t.TempDir(), "relais-shell")
	cfg := Config{Racine: t.TempDir(), DossierEtat: t.TempDir(), SocketShell: serviceShell(t, dossier)}
	return NouveauFournisseur(cfg, &agentclient.EtatLocal{}), dossier
}

// TestShellPTY: the shell runs in a pseudo-terminal, in the relais-shell
// service's folder; the end of the process closes the stream (EOF, "fin
// du flux").
func TestShellPTY(t *testing.T) {
	f, dossier := fournisseurShell(t)
	fl := ouvrirShell(t, f, 80, 24)
	l := lire(fl)
	sortie := commande(t, fl, l, "tty; pwd")
	if !strings.Contains(sortie, "/dev/pts/") {
		t.Fatalf("pas de pseudo-terminal : %q", sortie)
	}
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

// TestShellEnvironnement: the environment is rebuilt, without any
// variable of the service or token; HOME is relais-shell's folder, not
// the agent's state.
func TestShellEnvironnement(t *testing.T) {
	t.Setenv("RELAIS_AGENT_STATE_DIR", "/var/lib/relais")
	t.Setenv("RELAIS_JETON", "jeton-secret-0123")
	t.Setenv("INVOCATION_ID", "service-systemd")
	f, dossier := fournisseurShell(t)
	fl := ouvrirShell(t, f, 80, 24)
	l := lire(fl)
	sortie := commande(t, fl, l, "env")
	for _, interdit := range []string{"RELAIS_", "jeton-secret-0123", "INVOCATION_ID"} {
		if strings.Contains(sortie, interdit) {
			t.Fatalf("%q dans l'environnement du shell : %q", interdit, sortie)
		}
	}
	for _, attendu := range []string{"HOME=" + dossier, "TERM=xterm-256color", "USER=", "PATH=", "LANG="} {
		if !strings.Contains(sortie, attendu) {
			t.Fatalf("%q absent de l'environnement : %q", attendu, sortie)
		}
	}
}

// TestShellTaille: the initial size is that of flux.ouvrir, flux.taille
// changes it; Break has no effect.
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

// TestTroisShellsAuPlus: a fourth shell is refused ("trop de shells");
// closing one frees a slot.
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
	shells[0].Close() // a second close does not free another slot
	ouvrirShell(t, f, 80, 24)
	_, err = f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 9, Type: agentproto.TypeShell, Cols: 80, Lignes: 24})
	if !errors.Is(err, ErrTropDeShells) {
		t.Fatalf("place libérée deux fois : %v", err)
	}
}

// TestShellSansService: the agent never starts a shell itself. Without a
// configured relais-shell socket, the type is not served; socket absent,
// refusal "shell indisponible" without keeping a slot.
func TestShellSansService(t *testing.T) {
	f := NouveauFournisseur(Config{Racine: t.TempDir(), DossierEtat: t.TempDir()}, &agentclient.EtatLocal{})
	o := agentproto.OuvrirFlux{Canal: 8, Type: agentproto.TypeShell, Cols: 80, Lignes: 24}
	if _, err := f.Ouvrir(context.Background(), o); !errors.Is(err, ErrTypeNonServi) {
		t.Fatalf("sans socket : %v", err)
	}
	f = NouveauFournisseur(Config{Racine: t.TempDir(), DossierEtat: t.TempDir(), SocketShell: filepath.Join(t.TempDir(), "absent.sock")}, &agentclient.EtatLocal{})
	for i := 0; i < maxShells+1; i++ {
		if _, err := f.Ouvrir(context.Background(), o); !errors.Is(err, ErrShellIndisponible) || err.Error() != "shell indisponible" {
			t.Fatalf("socket absent : %v", err)
		}
	}
}

// TestTrameShell: the bytes typed go in data frames (a write that is too
// long is split), the size in a size frame; a connection that does not
// start with the size is refused.
func TestTrameShell(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	long := bytes.Repeat([]byte("x"), maxTrameShell+10)
	go func() {
		ecrireTailleShell(a, 132, 40)
		fl := &fluxShellDistant{conn: a, liberer: func() {}}
		fl.Write([]byte("ls\n"))
		fl.Write(long)
		fl.Taille(0, 0) // no effect: nothing is sent
		fl.Taille(80, 24)
	}()
	attendues := []struct {
		typ byte
		n   int
	}{{trameTaille, 4}, {trameDonnees, 3}, {trameDonnees, maxTrameShell}, {trameDonnees, 10}, {trameTaille, 4}}
	var recu []byte
	for i, at := range attendues {
		typ, p, err := lireTrameShell(b)
		if err != nil || typ != at.typ || len(p) != at.n {
			t.Fatalf("trame %d : %c %d %v", i, typ, len(p), err)
		}
		if typ == trameDonnees {
			recu = append(recu, p...)
		}
		if i == 0 {
			if c, l := tailleShell(p); c != 132 || l != 40 {
				t.Fatalf("taille %d × %d", c, l)
			}
		}
	}
	if !bytes.Equal(recu, append([]byte("ls\n"), long...)) {
		t.Fatal("données altérées")
	}

	c, s := net.Pipe()
	defer c.Close()
	go (&fluxShellDistant{conn: c, liberer: func() {}}).Write([]byte("id\n"))
	if err := ServirShell(s, t.TempDir()); err == nil {
		t.Fatal("connexion sans taille acceptée")
	}
}
