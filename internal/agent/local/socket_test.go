package local

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// admisTest are the uids admitted on the socket during the tests (none
// by default), read by the server while a test changes them.
var admisTest atomic.Pointer[[]uint32]

func init() {
	admisTest.Store(&[]uint32{})
	uidsAdmis = func() []uint32 { return *admisTest.Load() }
}

// admettre replaces the uids admitted on the socket for the duration of
// the test.
func admettre(t *testing.T, uids ...uint32) {
	t.Helper()
	avant := admisTest.Swap(&uids)
	t.Cleanup(func() { admisTest.Store(avant) })
}

// servirTest serves s on a fresh socket (short path: 108 bytes at most)
// and returns its path.
func servirTest(t *testing.T, s Service) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	chemin := filepath.Join(dir, "s")
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- Servir(ctx, chemin, s) }()
	t.Cleanup(func() {
		annuler()
		if err := <-fini; err != nil {
			t.Errorf("Servir : %v", err)
		}
	})
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(chemin); err == nil {
			st, _ := os.Stat(chemin)
			if st.Mode().Perm() != 0o660 {
				t.Fatalf("socket en %v", st.Mode().Perm())
			}
			return chemin
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("socket jamais créée")
	return ""
}

// parLaSocket serves s and returns the socket client, the test's uid
// admitted.
func parLaSocket(t *testing.T, s Service) Service {
	t.Helper()
	admettre(t, uint32(os.Getuid()))
	c, err := Client(servirTest(t, s))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSocketIdentite(t *testing.T) {
	f := &Faux{EtatHub: EtatHub{Provisionne: true, Nom: "Relais-04"}}
	admettre(t, 0, uint32(os.Getuid())+1)
	c, err := Client(servirTest(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Fichiers("echange"); err == nil {
		t.Fatal("uid étranger servi")
	}
	if h := c.Hub(); h.Nom != "" {
		t.Fatalf("uid étranger servi : %+v", h)
	}
	if err := c.ConnexionSSH(agentproto.SSHConnexion{Action: "entree"}); err == nil || len(f.Connexions) != 0 {
		t.Fatalf("connexion remontée : %v", err)
	}
	admettre(t, uint32(os.Getuid()))
	if h := c.Hub(); h.Nom != "Relais-04" {
		t.Fatalf("%+v", h)
	}
}

func TestErreursParLaSocket(t *testing.T) {
	f := &Faux{EtatWifi: agentproto.EtatWifi{SSID: "Relais-04", Source: "hub"}}
	c := parLaSocket(t, f)
	if err := c.ChangerWifiLocal(Identite{}, "autre", "mot-de-passe"); !errors.Is(err, ErrGereParLeHub) {
		t.Fatalf("%v", err)
	}
	if w := c.Wifi(); w.SSID != "Relais-04" {
		t.Fatalf("%+v", w)
	}
	if err := c.ActiverProfil(Identite{}, "inconnu"); err == nil || err.Error() != "profil inconnu" {
		t.Fatalf("%v", err)
	}
}

// --- Console ---

type termTest struct {
	mu      sync.Mutex
	recu    []byte
	sortie  chan []byte
	main    bool
	taille  [2]int
	breaks  int
	ferme   chan struct{}
	unefois sync.Once
}

func (p *termTest) Read(b []byte) (int, error) {
	select {
	case d := <-p.sortie:
		return copy(b, d), nil
	case <-p.ferme:
		return 0, io.EOF
	}
}
func (p *termTest) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recu = append(p.recu, b...)
	return len(b), nil
}
func (p *termTest) Close() error { p.unefois.Do(func() { close(p.ferme) }); return nil }
func (p *termTest) Taille(c, l int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.taille = [2]int{c, l}
	return nil
}
func (p *termTest) PrendreLaMain() error { p.mu.Lock(); defer p.mu.Unlock(); p.main = true; return nil }
func (p *termTest) RendreLaMain() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.main {
		return errors.New("pas la main")
	}
	p.main = false
	return nil
}
func (p *termTest) Clavier() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.main }
func (p *termTest) Break() error  { p.mu.Lock(); defer p.mu.Unlock(); p.breaks++; return nil }

func TestConsoleParLaSocket(t *testing.T) {
	p := &termTest{sortie: make(chan []byte, 4), ferme: make(chan struct{})}
	f := &Faux{OuvrirConsole: func(port string) (Terminal, error) {
		if port != "console1" {
			return nil, errors.New("port inconnu")
		}
		return p, nil
	}}
	c := parLaSocket(t, f)
	if _, err := c.Console(Identite{}, "console9", 80, 24); err == nil || err.Error() != "port inconnu" {
		t.Fatalf("%v", err)
	}
	term, err := c.Console(Identite{}, "console1", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	if term.Clavier() {
		t.Fatal("clavier sans l'avoir pris")
	}
	if err := term.PrendreLaMain(); err != nil || !term.Clavier() {
		t.Fatalf("main : %v", err)
	}
	if _, err := term.Write([]byte("show ver\r")); err != nil {
		t.Fatal(err)
	}
	if err := term.Taille(132, 40); err != nil {
		t.Fatal(err)
	}
	if err := term.Break(); err != nil {
		t.Fatal(err)
	}
	p.sortie <- []byte("SW#")
	buf := make([]byte, 16)
	n, err := io.ReadAtLeast(term, buf, 3)
	if err != nil || string(buf[:n]) != "SW#" {
		t.Fatalf("%q %v", buf[:n], err)
	}
	if err := term.RendreLaMain(); err != nil {
		t.Fatal(err)
	}
	if err := term.RendreLaMain(); err == nil || err.Error() != "pas la main" {
		t.Fatalf("%v", err)
	}
	p.mu.Lock()
	recu, taille, breaks := string(p.recu), p.taille, p.breaks
	p.mu.Unlock()
	if recu != "show ver\r" || taille != [2]int{132, 40} || breaks != 1 {
		t.Fatalf("%q %v %d", recu, taille, breaks)
	}
	// The console closed on the box side ends the reading.
	p.Close()
	if _, err := io.ReadAll(term); err != nil {
		t.Fatal(err)
	}
}

// --- Tools ---

type outilsTest struct{ outils.Outils }

func (outilsTest) Ping(ctx context.Context, cible string, n int) (string, error) {
	if cible != "192.0.2.1" || n != 3 {
		return "", errors.New("cible refusée")
	}
	return "p1", nil
}

func (outilsTest) Suivre(id string) (<-chan string, func() outils.Resultat, error) {
	if id != "p1" {
		return nil, nil, errors.New("inconnu")
	}
	c := make(chan string, 3)
	c <- "64 bytes from 192.0.2.1"
	c <- "64 bytes from 192.0.2.1"
	close(c)
	return c, func() outils.Resultat {
		return outils.Resultat{ID: "p1", Type: "ping", Fin: 2, Lignes: []string{"a", "b"}}
	}, nil
}

func (outilsTest) Liste() []outils.Resultat { return []outils.Resultat{{ID: "p1", Type: "ping"}} }

func TestOutilsParLaSocket(t *testing.T) {
	c := parLaSocket(t, &Faux{LesOutils: outilsTest{}})
	o := c.Outils()
	if _, err := o.Ping(context.Background(), "198.51.100.1", 3); err == nil {
		t.Fatal("cible acceptée")
	}
	id, err := o.Ping(context.Background(), "192.0.2.1", 3)
	if err != nil || id != "p1" {
		t.Fatalf("%q %v", id, err)
	}
	lignes, resultat, err := o.Suivre(id)
	if err != nil {
		t.Fatal(err)
	}
	var l []string
	for s := range lignes {
		l = append(l, s)
	}
	if len(l) != 2 || l[0] != "64 bytes from 192.0.2.1" {
		t.Fatalf("%q", l)
	}
	if r := resultat(); r.ID != "p1" || r.Fin != 2 || len(r.Lignes) != 2 {
		t.Fatalf("%+v", r)
	}
	if r := o.Liste(); len(r) != 1 || r[0].ID != "p1" {
		t.Fatalf("%+v", r)
	}
}
