package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// deposerSession écrit une session terminée dans dossier/sessions.
func deposerSession(t *testing.T, dossier, nom string, m agentproto.SessionLocale) {
	t.Helper()
	d := filepath.Join(dossier, DossierSessions)
	os.MkdirAll(d, 0o700)
	if err := os.WriteFile(filepath.Join(d, nom+".cast"), []byte(`{"version":2,"width":80,"height":24}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(d, nom+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// fauxHubSessions reçoit les dépôts ; refuser fait répondre 503.
type fauxHubSessions struct {
	mu      sync.Mutex
	refuser bool
	recus   []agentproto.SessionLocale
	casts   []string
	jetons  []string
}

func (h *fauxHubSessions) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Method != http.MethodPost || r.URL.Path != "/agent/v1/sessions" {
		http.NotFound(w, r)
		return
	}
	h.jetons = append(h.jetons, r.Header.Get("Authorization"))
	if h.refuser {
		http.Error(w, "indisponible", http.StatusServiceUnavailable)
		return
	}
	var m agentproto.SessionLocale
	if err := json.Unmarshal([]byte(r.FormValue("meta")), &m); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f, _, err := r.FormFile("cast")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	b, _ := io.ReadAll(f)
	h.recus = append(h.recus, m)
	h.casts = append(h.casts, string(b))
	w.WriteHeader(http.StatusCreated)
}

func (h *fauxHubSessions) nbRecus() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.recus) }

func TestEnvoiReprise(t *testing.T) {
	dossier := t.TempDir()
	m := agentproto.SessionLocale{Port: "console1", UtilisateurID: 7, Identifiant: "lea", Debut: 1796227200, Fin: 1796227800, Octets: 12}
	deposerSession(t, dossier, "20261203T100000Z-console1", m)
	hub := &fauxHubSessions{refuser: true}
	srv := httptest.NewServer(hub)
	defer srv.Close()
	e, err := OuvrirEnregistrements(dossier, srv.Client(), func() string { return srv.URL + "/agent/v1" }, "jeton-agent")
	if err != nil {
		t.Fatal(err)
	}

	// Hub en panne : rien n'est retiré.
	if err := e.Deposer(context.Background()); err == nil {
		t.Error("dépôt refusé sans erreur")
	}
	cast := filepath.Join(dossier, DossierSessions, "20261203T100000Z-console1.cast")
	if _, err := os.Stat(cast); err != nil {
		t.Fatalf("session retirée après un refus : %v", err)
	}

	// Hub revenu, signalé par le lien : la session part et est archivée.
	hub.mu.Lock()
	hub.refuser = false
	hub.mu.Unlock()
	ctx, fin := context.WithCancel(context.Background())
	defer fin()
	connecte := make(chan struct{}, 1)
	go e.Surveiller(ctx, connecte)
	connecte <- struct{}{}
	limite := time.Now().Add(5 * time.Second)
	for hub.nbRecus() == 0 && time.Now().Before(limite) {
		time.Sleep(10 * time.Millisecond)
	}
	hub.mu.Lock()
	recus, casts, jetons := hub.recus, hub.casts, hub.jetons
	hub.mu.Unlock()
	if len(recus) != 1 || recus[0] != m || casts[0] != `{"version":2,"width":80,"height":24}`+"\n" {
		t.Fatalf("reçu : %+v %q", recus, casts)
	}
	for _, j := range jetons {
		if j != "Bearer jeton-agent" {
			t.Errorf("Authorization %q", j)
		}
	}
	limite = time.Now().Add(5 * time.Second)
	for time.Now().Before(limite) {
		if _, err := os.Stat(cast + ".envoye"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, chemin := range []string{cast + ".envoye", filepath.Join(dossier, DossierSessions, "20261203T100000Z-console1.json.envoye")} {
		if _, err := os.Stat(chemin); err != nil {
			t.Errorf("archive absente : %v", err)
		}
	}
	if _, err := os.Stat(cast); err == nil {
		t.Error("session toujours en attente après le dépôt")
	}

	// Un nouveau passage ne renvoie rien.
	if err := e.Deposer(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := hub.nbRecus(); n != 1 {
		t.Errorf("%d dépôts, 1 attendu", n)
	}
}

func TestSessionEnCoursPasEnvoyee(t *testing.T) {
	dossier := t.TempDir()
	s, l, _ := salleTest(t, dossier)
	local, _ := s.entrer(false, 7, "lea", 80, 24)
	go l.emettre(t, "x")
	attendreSortie(t, local, "x")

	hub := &fauxHubSessions{}
	srv := httptest.NewServer(hub)
	defer srv.Close()
	e, _ := OuvrirEnregistrements(dossier, srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	if err := e.Deposer(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := hub.nbRecus(); n != 0 {
		t.Fatalf("session en cours envoyée")
	}
	local.Close()
	if err := e.Deposer(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := hub.nbRecus(); n != 1 {
		t.Fatalf("%d dépôts après la fin, 1 attendu", n)
	}
}

func TestSessionInterrompueEnvoyee(t *testing.T) {
	// Coupure de courant : méta sans fin, aucune salle ouverte.
	dossier := t.TempDir()
	deposerSession(t, dossier, "20261203T100000Z-console2", agentproto.SessionLocale{Port: "console2", UtilisateurID: 7, Identifiant: "lea", Debut: 1796227200})
	hub := &fauxHubSessions{}
	srv := httptest.NewServer(hub)
	defer srv.Close()
	e, _ := OuvrirEnregistrements(dossier, srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	if err := e.Deposer(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(hub.recus) != 1 || hub.recus[0].Fin < hub.recus[0].Debut {
		t.Fatalf("reçu : %+v", hub.recus)
	}
}

// TestDepotRevoque : un 401 « revoque » au dépôt d'une session est signalé
// (SurRevoque) et rendu comme agentclient.ErrRevoque ; la session reste.
func TestDepotRevoque(t *testing.T) {
	dossier := t.TempDir()
	deposerSession(t, dossier, "20261203T100000Z-console1", agentproto.SessionLocale{Port: "console1", Debut: 1796227200, Fin: 1796227800})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { agentproto.RefuserRevoque(w) }))
	defer srv.Close()
	e, err := OuvrirEnregistrements(dossier, srv.Client(), func() string { return srv.URL + "/agent/v1" }, "jeton-agent")
	if err != nil {
		t.Fatal(err)
	}
	signale := 0
	e.SurRevoque = func() { signale++ }
	if err := e.Deposer(context.Background()); !errors.Is(err, agentclient.ErrRevoque) {
		t.Fatalf("%v", err)
	}
	if signale != 1 {
		t.Fatalf("révocation signalée %d fois", signale)
	}
	if _, err := os.Stat(filepath.Join(dossier, DossierSessions, "20261203T100000Z-console1.cast")); err != nil {
		t.Fatal(err)
	}
}
