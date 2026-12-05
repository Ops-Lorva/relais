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

// agentTest est le boîtier des tests : le vrai fournisseur et le vrai
// client de l'agent, dont l'unique port série est l'esclave d'un
// pseudo-terminal. Côté maître, un équipement joué par le test répond
// « SW# » à chaque retour chariot.
type agentTest struct {
	Rep     agentproto.ReponseAppairage
	Dossier string // état de l'agent : agent.json, reglages.json

	maitre   *os.File
	mu       sync.Mutex
	recu     bytes.Buffer // tout ce que l'équipement a reçu
	reglages chan agentproto.Reglages
}

// lancerAgent appaire un boîtier sur le hub avec le code, puis le connecte
// à l'URL d'agent rendue par l'appairage, jusqu'à la fin du test.
func lancerAgent(t *testing.T, urlHub, code string) *agentTest {
	t.Helper()
	return lancerAgentAvec(t, urlHub, code, nil)
}

// lancerAgentAvec fait de même ; envelopper, s'il est donné, enveloppe le
// fournisseur de flux de l'agent (flux tcp mené à un équipement du test).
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
	// Enregistré après les t.TempDir : l'agent est arrêté, sonde comprise,
	// avant que ses dossiers ne soient supprimés.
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

// equipement joue l'équipement branché sur le port : il garde ce qu'il
// reçoit et répond « SW# » après chaque retour chariot. Tant que
// l'esclave n'est pas ouvert, le maître rend EIO : on réessaie.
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

// Recu rend ce que l'équipement a reçu jusqu'ici.
func (a *agentTest) Recu() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.recu.String()
}

// attendreRecu attend que l'équipement ait reçu s.
func (a *agentTest) attendreRecu(t *testing.T, s string) {
	t.Helper()
	attendre(t, "l'équipement reçoit "+s, func() bool { return bytes.Contains([]byte(a.Recu()), []byte(s)) })
}

// attendreReglages attend des réglages de la version donnée.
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

// journalTest renvoie un journal dans celui du test.
type journalTest struct{ t *testing.T }

func (j journalTest) Write(p []byte) (int, error) {
	j.t.Log(string(bytes.TrimRight(p, "\n")))
	return len(p), nil
}

// echeance borne l'attente d'un événement par l'échéance du binaire de test
// (go test -timeout) plutôt que par une durée fixe, trop courte sous -race
// sur un runner chargé. Le dixième restant laisse un échec lisible et le
// temps aux nettoyages.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return 10 * time.Minute
	}
	return time.Until(d) * 9 / 10
}

// attendre sonde cond pendant delaiEtape au plus : une attente qui
// échoue nomme son étape au lieu de pendre jusqu'à l'échéance du test.
func attendre(t *testing.T, quoi string, cond func() bool) {
	t.Helper()
	attendreAu(t, delaiEtape, quoi, cond)
}
