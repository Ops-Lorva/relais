package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// agentTest is the tests' box: the agent's real provider and real client,
// whose only serial port is the slave of a pseudo-terminal. On the master
// side, a device played by the test answers "SW#" at each carriage
// return.
type agentTest struct {
	Rep     agentproto.ReponseAppairage
	Dossier string // agent state: agent.json, reglages.json

	maitre   *os.File
	mu       sync.Mutex
	recu     bytes.Buffer // everything the device has received
	reglages chan agentproto.Reglages
}

// lancerAgent pairs a box on the hub with the code, then connects it to
// the agent URL returned by the pairing, until the end of the test.
func lancerAgent(t *testing.T, urlHub, code string) *agentTest {
	t.Helper()
	return lancerAgentAvec(t, urlHub, code, nil)
}

// lancerAgentAvec does the same; envelopper, if given, wraps the agent's
// stream provider (tcp stream led to a test device).
func lancerAgentAvec(t *testing.T, urlHub, code string, envelopper func(*agent.Fournisseur) agentclient.Fournisseur) *agentTest {
	t.Helper()
	_, pub, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), urlHub, true, agentproto.DemandeAppairage{
		Code: code, NomHote: "relais-06", CleWGPublique: pub, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		t.Fatalf("appairage : %v", err)
	}

	maitre, esclave := ouvrirPTY(t)
	racine := t.TempDir()
	if err := os.MkdirAll(filepath.Join(racine, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(esclave, filepath.Join(racine, "dev/ttyUSB0")); err != nil {
		t.Fatal(err)
	}
	a := &agentTest{Rep: rep, Dossier: t.TempDir(), maitre: maitre, reglages: make(chan agentproto.Reglages, 8)}
	go a.equipement()

	etat := &agentclient.EtatLocal{BoitierID: rep.BoitierID, Nom: rep.Nom, URLAgent: rep.URLAgent, Jeton: rep.JetonAgent}
	f := agent.NouveauFournisseur(agent.Config{Racine: racine, DossierEtat: a.Dossier, Vitesse: 9600}, etat)
	ctx, annuler := context.WithCancel(context.Background())
	changements := make(chan struct{}, 1)
	surveille := make(chan struct{})
	go func() { defer close(surveille); f.Surveiller(ctx, changements) }()
	var fournisseur agentclient.Fournisseur = f
	if envelopper != nil {
		fournisseur = envelopper(f)
	}
	c := &agentclient.Client{
		URLAgent:    rep.URLAgent,
		Jeton:       rep.JetonAgent,
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour("relais-06") },
		Etat:        f.Etat,
		Changements: changements,
		Fournisseur: fournisseur,
		SurReglages: func(r agentproto.Reglages) error {
			if err := agent.StockerReglages(a.Dossier, r); err != nil {
				return err
			}
			a.reglages <- r
			return nil
		},
		Log: log.New(journalTest{t}, "agent: ", 0),
	}
	fini := make(chan error, 1)
	go func() { fini <- c.Executer(ctx) }()
	// Registered after the t.TempDir calls: the agent is stopped, probe
	// included, before its folders are deleted.
	t.Cleanup(func() {
		annuler()
		select {
		case err := <-fini:
			if err != nil {
				t.Errorf("Executer rend %v", err)
			}
		case <-time.After(echeance(t)):
			t.Error("l'agent ne s'arrête pas")
		}
		select {
		case <-surveille:
		case <-time.After(echeance(t)):
			t.Error("la surveillance des ports ne s'arrête pas")
		}
	})
	return a
}

// equipement plays the device plugged into the port: it keeps what it
// receives and answers "SW#" after each carriage return. As long as the
// slave is not open, the master returns EIO: retry.
func (a *agentTest) equipement() {
	b := make([]byte, 256)
	for {
		n, err := a.maitre.Read(b)
		if errors.Is(err, syscall.EIO) {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if err != nil {
			return
		}
		a.mu.Lock()
		a.recu.Write(b[:n])
		a.mu.Unlock()
		for range bytes.Count(b[:n], []byte("\r")) {
			if _, err := a.maitre.Write([]byte("\r\nSW#")); err != nil {
				return
			}
		}
	}
}

// Recu returns what the device has received so far.
func (a *agentTest) Recu() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.recu.String()
}

// attendreRecu waits until the device has received s.
func (a *agentTest) attendreRecu(t *testing.T, s string) {
	t.Helper()
	attendre(t, "l'équipement reçoit "+s, func() bool { return bytes.Contains([]byte(a.Recu()), []byte(s)) })
}

// attendreReglages waits for settings of the given version.
func (a *agentTest) attendreReglages(t *testing.T, version int64) agentproto.Reglages {
	t.Helper()
	limite := time.After(delaiEtape)
	for {
		select {
		case r := <-a.reglages:
			if r.Version == version {
				return r
			}
		case <-limite:
			t.Fatalf("réglages version %d jamais reçus", version)
		}
	}
}

func ouvrirPTY(t *testing.T) (*os.File, string) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("pas de pseudo-terminal : %v", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(fd)
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		unix.Close(fd)
		t.Fatal(err)
	}
	maitre := os.NewFile(uintptr(fd), "/dev/ptmx")
	t.Cleanup(func() { maitre.Close() })
	return maitre, fmt.Sprintf("/dev/pts/%d", n)
}

// journalTest sends a log into the test's.
type journalTest struct{ t *testing.T }

func (j journalTest) Write(p []byte) (int, error) {
	j.t.Log(string(bytes.TrimRight(p, "\n")))
	return len(p), nil
}

// echeance bounds the wait for an event by the test binary's deadline (go
// test -timeout) rather than by a fixed duration, too short under -race
// on a loaded runner. The remaining tenth leaves a readable failure and
// time for cleanups.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return 10 * time.Minute
	}
	return time.Until(d) * 9 / 10
}

// attendre polls cond for delaiEtape at most: a wait that fails names its
// step instead of hanging until the test's deadline.
func attendre(t *testing.T, quoi string, cond func() bool) {
	t.Helper()
	attendreAu(t, delaiEtape, quoi, cond)
}
