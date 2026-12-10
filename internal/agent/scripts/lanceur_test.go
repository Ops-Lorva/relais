package scripts

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// systemdFaux plays systemd's role for relais-script@<id>.service: "start"
// reads the dropped token (LoadCredential), creates the execution's
// folder (StateDirectory, 0700) and starts the executor; "stop"
// interrupts it (SIGTERM to the script).
type systemdFaux struct {
	t       *testing.T
	jetons  string
	execs   string
	socket  string
	mu      sync.Mutex
	unites  []string
	arrets  map[string]context.CancelFunc
	fins    sync.WaitGroup
	refuser bool
}

func (s *systemdFaux) systemctl(args ...string) error {
	unite := args[len(args)-1]
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unites = append(s.unites, strings.Join(args, " "))
	if args[0] == "stop" {
		if a := s.arrets[unite]; a != nil {
			a()
		}
		return nil
	}
	if s.refuser {
		return fmt.Errorf("Job for %s failed", unite)
	}
	id := strings.TrimSuffix(unite[strings.Index(unite, "@")+1:], ".service")
	jeton, err := os.ReadFile(filepath.Join(s.jetons, id+".jeton"))
	if err != nil {
		return err
	}
	dossier := filepath.Join(s.execs, id)
	if err := os.MkdirAll(dossier, 0o700); err != nil {
		return err
	}
	ctx, arreter := context.WithCancel(context.Background())
	s.arrets[unite] = arreter
	s.fins.Add(1)
	go func() {
		defer s.fins.Done()
		executer(ctx, s.socket, id, string(jeton), dossier)
	}()
	return nil
}

// bancSocket is an engine whose launcher is systemd's, with systemdFaux
// and the executor's real socket (current uid admitted).
func bancSocket(t *testing.T) (*moteur, *systemdFaux, *serveur) {
	t.Helper()
	ctx, arreter := context.WithCancel(context.Background())
	dossier := t.TempDir()
	socket := filepath.Join(t.TempDir(), "agent.sock")
	srv := nouveauServeur(os.Getuid())
	if err := srv.servir(ctx, socket); err != nil {
		t.Fatal(err)
	}
	sd := &systemdFaux{t: t, jetons: filepath.Join(dossier, DossierJetons), execs: t.TempDir(), socket: socket, arrets: map[string]context.CancelFunc{}}
	m, err := nouveauMoteur(ctx, Composants{Dossier: dossier, Socket: socket}, &lanceurSystemd{jetons: sd.jetons, srv: srv, systemctl: sd.systemctl})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		arreter()
		m.attendreTout()
		sd.fins.Wait()
	})
	k := nouvelleCle(t)
	m.conf.recevoir(k.annonce(nil), time.Unix(1, 0))
	b := &banc{m: m, k: k}
	b.publier(t, "etapes", archiveDe(t, "etapes", ""))
	b.publier(t, "court", archive(t, map[string]string{"relais.yaml": "nom: Court\npublic: technicien\nexecutable: run.sh\n", "run.sh": "#!/bin/sh\nsleep 0.3\n"}))
	b.publier(t, "reseau", archive(t, map[string]string{"relais.yaml": "nom: Réseau\npublic: technicien\nbesoin: [reseau]\nexecutable: run.sh\n", "run.sh": "#!/bin/sh\nexec sleep 30\n"}))
	return m, sd, srv
}

// TestExecuteurParSocket: through systemd, the executor receives the
// description through the socket with the token dropped for the unit, and
// relays the output; the token is emptied at the end; "besoin: reseau"
// picks relais-script-reseau@; the cancellation stops the unit.
func TestExecuteurParSocket(t *testing.T) {
	m, sd, _ := bancSocket(t)
	id := lancer(t, m, Demande{ID: "x-1", Slug: "etapes", Version: "1.0.0", Params: map[string]string{"cible": "sw1"},
		Secrets: map[string]string{"RELAIS_ACCES_PASS": "s3cret"}, Origine: agentproto.OrigineHub, Technicien: true})
	s := suivre(t, m, id)
	if s.fin.Code != 3 || len(s.etapes) != 4 || s.etapes[2].Message != Masque || !strings.Contains(strings.Join(s.lignes, "\n"), "cible=sw1") {
		t.Fatalf("par la socket : %+v", s)
	}
	if b, err := os.ReadFile(filepath.Join(sd.jetons, "x-1.jeton")); err != nil || len(b) != 0 {
		t.Fatalf("jeton après la fin : %q %v", b, err)
	}
	if st, err := os.Stat(sd.jetons); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("dossier des jetons : %v %v", st, err)
	}

	id = lancer(t, m, Demande{ID: "x-2", Slug: "reseau", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true})
	time.Sleep(100 * time.Millisecond)
	if err := m.Annuler(id); err != nil {
		t.Fatal(err)
	}
	if s := suivre(t, m, id); s.fin.Code != agentproto.CodeAnnulee {
		t.Fatalf("annulée : %+v", s.fin)
	}
	sd.mu.Lock()
	unites := strings.Join(sd.unites, "\n")
	sd.mu.Unlock()
	for _, u := range []string{"start relais-script@x-1.service", "start relais-script-reseau@x-2.service", "stop --no-block relais-script-reseau@x-2.service"} {
		if !strings.Contains(unites, u) {
			t.Errorf("%q absent de %q", u, unites)
		}
	}

	// The unit refused by systemd: start impossible, connection free.
	sd.refuser = true
	if _, err := m.Lancer(context.Background(), Demande{ID: "x-3", Slug: "etapes", Version: "1.0.0", Connexion: "console:console1", Origine: "hub", Technicien: true}); err == nil {
		t.Fatal("unité refusée : lancement rendu")
	}
	sd.refuser = false
	if _, err := m.Lancer(context.Background(), Demande{ID: "x-4", Slug: "etapes", Version: "1.0.0", Connexion: "console:console1", Origine: "hub", Technicien: true}); err != nil {
		t.Fatalf("connexion restée prise : %v", err)
	}
	suivre(t, m, "x-4")
}

// TestJetonExecuteur: the socket refuses a wrong token, a second executor
// for the same execution, and another uid.
func TestJetonExecuteur(t *testing.T) {
	ctx, arreter := context.WithCancel(context.Background())
	defer arreter()
	socket := filepath.Join(t.TempDir(), "agent.sock")
	srv := nouveauServeur(os.Getuid())
	if err := srv.servir(ctx, socket); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(socket); err != nil || st.Mode().Perm() != 0o666 {
		t.Fatalf("socket : %v %v", st, err)
	}
	srv.attendre(description{ID: "x-1", Env: []string{"RELAIS_ACCES_PASS=s3cret"}}, "bon-jeton", func(int, []byte) {})
	demander := func(q trameSocket) trameSocket {
		c, err := net.Dial("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		json.NewEncoder(c).Encode(q)
		var r trameSocket
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		lireTrame(bufio.NewReader(c), &r)
		return r
	}
	for _, q := range []trameSocket{{Op: "executer", ID: "x-1", Jeton: "faux"}, {Op: "executer", ID: "x-2", Jeton: "bon-jeton"}, {Op: "autre", ID: "x-1", Jeton: "bon-jeton"}} {
		if r := demander(q); r.Description != nil || r.Erreur == "" {
			t.Fatalf("%+v : %+v", q, r)
		}
	}
	if r := demander(trameSocket{Op: "executer", ID: "x-1", Jeton: "bon-jeton"}); r.Description == nil || r.Description.ID != "x-1" {
		t.Fatalf("bon jeton : %+v", r)
	}
	if r := demander(trameSocket{Op: "executer", ID: "x-1", Jeton: "bon-jeton"}); r.Description != nil {
		t.Fatal("second exécuteur admis")
	}
	// An uid other than relais-script's: connection closed without an
	// answer.
	autre := nouveauServeur(os.Getuid() + 1)
	socket = filepath.Join(t.TempDir(), "autre.sock")
	if err := autre.servir(ctx, socket); err != nil {
		t.Fatal(err)
	}
	autre.attendre(description{ID: "x-3"}, "j3", func(int, []byte) {})
	if r := demander(trameSocket{Op: "executer", ID: "x-3", Jeton: "j3"}); r.Description != nil || r.Erreur != "" {
		t.Fatalf("autre uid : %+v", r)
	}
}

// TestIsolementReel (Pi, root, package installed): a script started by
// relais-script@.service reads neither the agent's state nor the serial
// ports, only writes in its folder (0700), and the tunnel is closed to
// it. RELAIS_TEST_PI=1 on the acceptance box, as root, relais-agent
// stopped (the test serves CheminSocket in its place); test store and
// trust in a temporary folder, tokens in /var/lib/relais
// (LoadCredential).
func TestIsolementReel(t *testing.T) {
	if os.Getenv("RELAIS_TEST_PI") == "" {
		t.Skip("recette sur le Pi seulement (RELAIS_TEST_PI=1)")
	}
	ctx, arreter := context.WithCancel(context.Background())
	defer arreter()
	u, err := user.Lookup("relais-script")
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	srv := nouveauServeur(uid)
	if err := srv.servir(ctx, CheminSocket); err != nil {
		t.Fatal(err)
	}
	m, err := nouveauMoteur(ctx, Composants{Dossier: t.TempDir()}, &lanceurSystemd{jetons: "/var/lib/relais/" + DossierJetons, srv: srv, systemctl: systemctl})
	if err != nil {
		t.Fatal(err)
	}
	k := nouvelleCle(t)
	m.conf.recevoir(k.annonce(nil), time.Unix(1, 0))
	b := &banc{m: m, k: k}
	b.publier(t, "isolement", archive(t, map[string]string{
		"relais.yaml": "nom: Isolement\npublic: technicien\nexecutable: run.sh\n",
		"run.sh": "#!/bin/sh\nfor f in /var/lib/relais/agent.json /var/lib/relais/techniciens.json /var/lib/relais/cles_ssh.json /dev/ttyUSB0 /dev/ttyACM0; do\n" +
			"  if cat \"$f\" >/dev/null 2>&1; then echo \"LU $f\"; fi\ndone\n" +
			"touch /etc/relais-essai 2>/dev/null && echo 'ECRIT /etc'\ntouch ./essai && echo 'ECRIT dossier'\nstat -c 'DROITS %a %U' .\n" +
			"ping -c1 -W1 -I relais0 10.255.0.1 >/dev/null 2>&1 && echo 'TUNNEL ouvert'\nid -un\n",
	}))
	s := suivre(t, m, lancer(t, m, Demande{Slug: "isolement", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true}))
	sortie := strings.Join(s.lignes, "\n")
	for _, interdit := range []string{"LU ", "ECRIT /etc", "TUNNEL ouvert"} {
		if strings.Contains(sortie, interdit) {
			t.Errorf("%q : %s", interdit, sortie)
		}
	}
	for _, attendu := range []string{"ECRIT dossier", "DROITS 700 relais-script", "relais-script"} {
		if !strings.Contains(sortie, attendu) {
			t.Errorf("%q absent : %s", attendu, sortie)
		}
	}
}

// TestExecuterHorsUnite: without a credential (outside relais-script@),
// or with an invalid id, the executor refuses outright.
func TestExecuterHorsUnite(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	if err := Executer(context.Background(), "x-1"); err == nil || !strings.Contains(err.Error(), "CREDENTIALS_DIRECTORY") {
		t.Fatalf("sans credential : %v", err)
	}
	if err := Executer(context.Background(), "../x"); !errors.Is(err, ErrDemande) {
		t.Fatalf("id invalide : %v", err)
	}
}

// TestEnvironnementDuMoteur: the script reaches the socket served by the
// engine (Composants.Socket) and the helper from Composants.Aide; when
// empty, the package's.
func TestEnvironnementDuMoteur(t *testing.T) {
	for _, c := range []struct {
		socket, aide          string
		attSocket, attDossier string
	}{
		{"", "", CheminSocket, DossierAide},
		{"/tmp/banc/agent.sock", "/tmp/banc/aide", "/tmp/banc/agent.sock", "/tmp/banc/aide"},
	} {
		m, err := nouveauMoteur(context.Background(), Composants{Dossier: t.TempDir(), Socket: c.socket, Aide: c.aide}, nil)
		if err != nil {
			t.Fatal(err)
		}
		env, _ := m.environnement(Demande{ID: "x-1"}, "jeton")
		for _, att := range []string{EnvSocket + "=" + c.attSocket, EnvAide + "=" + c.attDossier + "/relais.sh",
			EnvAidePython + "=" + c.attDossier + "/relais.py", "PATH=" + c.attDossier + ":/usr/bin:/bin", "PYTHONPATH=" + c.attDossier} {
			if !slices.Contains(env, att) {
				t.Errorf("%q absent de %q", att, env)
			}
		}
	}
}
