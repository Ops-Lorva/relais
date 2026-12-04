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

// serviceShell tient le rôle de relais-shell.socket : chaque connexion
// au socket rend la main à ServirShell, dans dossier (le home de
// relais-shell). Rend le chemin du socket.
func serviceShell(t *testing.T, dossier string) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "shell.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	// Le nettoyage attend la fin de chaque shell : bash écrit encore
	// .bash_history dans dossier après le SIGHUP, ce qui ferait échouer la
	// suppression du TempDir (« directory not empty »).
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

// fournisseurShell rend un fournisseur dont le shell passe par un service
// de test, et le dossier de départ de ce service.
func fournisseurShell(t *testing.T) (*Fournisseur, string) {
	t.Helper()
	dossier := filepath.Join(t.TempDir(), "relais-shell")
	cfg := Config{Racine: t.TempDir(), DossierEtat: t.TempDir(), SocketShell: serviceShell(t, dossier)}
	return NouveauFournisseur(cfg, &agentclient.EtatLocal{}), dossier
}

// TestShellPTY : le shell tourne dans un pseudo-terminal, dans le dossier
// du service relais-shell ; la fin du processus ferme le flux (EOF, « fin
// du flux »).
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

// TestShellEnvironnement : l'environnement est reconstruit, sans aucune
// variable du service ni jeton ; HOME est le dossier de relais-shell, pas
// l'état de l'agent.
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

// TestShellSansService : l'agent ne lance jamais de shell lui-même. Sans
// socket relais-shell configuré, le type n'est pas servi ; socket absent,
// refus « shell indisponible » sans garder de place.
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

// TestTrameShell : les octets tapés passent en trames de données (une
// écriture trop longue est découpée), la taille en trame de taille ; une
// connexion qui ne commence pas par la taille est refusée.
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
		fl.Taille(0, 0) // sans effet : rien n'est envoyé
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
