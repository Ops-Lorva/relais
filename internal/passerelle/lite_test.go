package passerelle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// greetLite sends a lite bonjour announcing caps and waits for bienvenue.
func (a *fauxAgent) greetLite(caps ...string) {
	a.t.Helper()
	a.envoyer(agentproto.TBonjour, agentproto.Bonjour{
		VersionProto: agentproto.VersionProto, VersionAgent: "1.4.0", NomHote: "unifi-ctrl",
		Mode: agentproto.ModeLite, Capabilities: caps,
	})
	a.attendre(agentproto.TBienvenue)
}

func boxMode(t *testing.T, h *hubTest, id int64) string {
	t.Helper()
	var mode string
	if err := h.d.DB.QueryRow(`SELECT mode FROM boitiers WHERE id = ?`, id).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return mode
}

func TestLiteBonjourRecordsModeAndCapabilities(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Unifi-01")
	a := h.connecter(t, jeton)
	a.greetLite(agentproto.CapShell, agentproto.CapTCP, agentproto.CapToolPing)
	if !h.p.Lite(id) {
		t.Fatal("Lite = false after a lite bonjour")
	}
	if got := h.p.Capabilities(id); !slices.Equal(got, []string{agentproto.CapShell, agentproto.CapTCP, agentproto.CapToolPing}) {
		t.Fatalf("Capabilities = %v", got)
	}
	if m := boxMode(t, h, id); m != agentproto.ModeLite {
		t.Fatalf("boitiers.mode = %q", m)
	}

	// Offline: the recorded mode answers.
	h.p.Fermer(id, "test")
	sousPeu(t, "offline", func() bool { return !h.p.EnLigne(id) })
	if !h.p.Lite(id) {
		t.Fatal("Lite = false for an offline lite box")
	}
	if got := h.p.Capabilities(id); got != nil {
		t.Fatalf("Capabilities offline = %v", got)
	}
}

func TestFullBoxIsNotLite(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	if h.p.Lite(id) || h.p.Capabilities(id) != nil || boxMode(t, h, id) != "" {
		t.Fatalf("full box: Lite=%v caps=%v mode=%q", h.p.Lite(id), h.p.Capabilities(id), boxMode(t, h, id))
	}
	m, _ := agentproto.Nouveau(agentproto.TProfils, agentproto.Profils{})
	if err := h.p.Envoyer(id, m); err != nil {
		t.Fatalf("Envoyer(profils) to a full box: %v", err)
	}
	a.attendre(agentproto.TProfils)
}

// TestLiteRecordedModeSticks: a box recorded lite (pairing) stays lite
// even if its bonjour does not say so.
func TestLiteRecordedModeSticks(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Unifi-01")
	h.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = ?`, id)
	a := h.connecter(t, jeton)
	a.saluer()
	if !h.p.Lite(id) {
		t.Fatal("Lite = false for a box recorded lite")
	}
	m, _ := agentproto.Nouveau(agentproto.TProfils, agentproto.Profils{})
	if err := h.p.Envoyer(id, m); !errors.Is(err, agentproto.ErrLiteRefused) {
		t.Fatalf("Envoyer(profils) = %v", err)
	}
	if boxMode(t, h, id) != agentproto.ModeLite {
		t.Fatal("the recorded mode was lost")
	}
}

func TestLiteEnvoyerRefusesHostOrders(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Unifi-01")
	a := h.connecter(t, jeton)
	a.greetLite(agentproto.CapShell, agentproto.CapTCP, agentproto.CapToolPing, agentproto.CapToolDNS)
	for _, typ := range []string{
		agentproto.TProfils, agentproto.TProfilActiver, agentproto.TReglages, agentproto.TTechniciens,
		agentproto.TClesSSH, agentproto.TTunnel, agentproto.TFichierPreparer, agentproto.TMajAgent,
		agentproto.TScripts, agentproto.TExecutionLancer, agentproto.TOperation,
	} {
		m, _ := agentproto.Nouveau(typ, nil)
		if err := h.p.Envoyer(id, m); !errors.Is(err, agentproto.ErrLiteRefused) {
			t.Errorf("Envoyer(%s) = %v, want ErrLiteRefused", typ, err)
		}
	}

	// An announced tool goes through, an absent one is refused.
	ping, _ := agentproto.Nouveau(agentproto.TOutilLancer, agentproto.OutilLancer{ID: "o1", Type: agentproto.OutilPing})
	if err := h.p.Envoyer(id, ping); err != nil {
		t.Fatalf("Envoyer(ping) = %v", err)
	}
	var o agentproto.OutilLancer
	a.attendre(agentproto.TOutilLancer).Lire(&o)
	if o.ID != "o1" {
		t.Fatalf("outil.lancer %+v", o)
	}
	scan, _ := agentproto.Nouveau(agentproto.TOutilLancer, agentproto.OutilLancer{ID: "o2", Type: agentproto.OutilScan})
	if err := h.p.Envoyer(id, scan); !errors.Is(err, agentproto.ErrLiteRefused) {
		t.Fatalf("Envoyer(scan without the capability) = %v", err)
	}
	stop, _ := agentproto.Nouveau(agentproto.TOutilArreter, agentproto.OutilArreter{ID: "o1"})
	if err := h.p.Envoyer(id, stop); err != nil {
		t.Fatalf("Envoyer(outil.arreter) = %v", err)
	}
}

func TestLiteDiffuserSkipsLiteBoxes(t *testing.T) {
	h := hubAgents(t)
	_, jFull := h.boitier(t, "Relais-06")
	_, jLite := h.boitier(t, "Unifi-01")
	full, lite := h.connecter(t, jFull), h.connecter(t, jLite)
	full.saluer()
	lite.greetLite(agentproto.CapShell)
	recus := lite.lireEnFond()
	m, _ := agentproto.Nouveau(agentproto.TReglages, agentproto.Reglages{Version: 4})
	if n := h.p.Diffuser(m); n != 1 {
		t.Fatalf("Diffuser = %d, want 1 (the lite box is skipped)", n)
	}
	full.attendre(agentproto.TReglages)
	select {
	case r := <-recus:
		t.Fatalf("the lite box received %s", r.Type)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestLiteOuvrirFluxRefusesForbiddenStreams(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Unifi-01")
	a := h.connecter(t, jeton)
	a.greetLite(agentproto.CapTCP, agentproto.CapWeb)
	recus := a.lireEnFond()
	for _, o := range []agentproto.OuvrirFlux{
		{Type: agentproto.TypeConsole, Port: "console1"},
		{Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH},
		// No shell announced.
		{Type: agentproto.TypeShell},
		// No web screen on a lite box in this version, even announced.
		{Type: agentproto.TypeWeb, Cible: "https://192.0.2.10/"},
	} {
		if _, err := h.p.OuvrirFlux(context.Background(), id, o); !errors.Is(err, agentproto.ErrLiteRefused) {
			t.Errorf("OuvrirFlux(%s %s) = %v, want ErrLiteRefused", o.Type, o.Cible, err)
		}
	}
	select {
	case r := <-recus:
		t.Fatalf("the lite box received %s", r.Type)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestLiteOuvrirFluxAllowsDeviceTCP(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Unifi-01")
	a := h.connecter(t, jeton)
	a.greetLite(agentproto.CapTCP)
	type result struct {
		f   agentproto.Flux
		err error
	}
	done := make(chan result, 1)
	go func() {
		f, err := h.p.OuvrirFlux(context.Background(), id, agentproto.OuvrirFlux{Type: agentproto.TypeTCP, Cible: "192.168.1.20:22"})
		done <- result{f, err}
	}()
	var o agentproto.OuvrirFlux
	a.attendre(agentproto.TFluxOuvrir).Lire(&o)
	a.envoyer(agentproto.TFluxOuvert, agentproto.FluxCanal{Canal: o.Canal})
	if r := <-done; r.err != nil {
		t.Fatal(r.err)
	} else {
		r.f.Close()
	}
}

func TestLitePairingRecordsMode(t *testing.T) {
	d, srv := hubAppairage(t)
	d.DB.Exec(`UPDATE codes_appairage SET mode = 'lite'`)
	code, corps := pairWithMode(t, srv, "K7Q4-9MZT", agentproto.ModeLite)
	if code != http.StatusOK {
		t.Fatalf("code %d : %s", code, corps)
	}
	var mode string
	d.DB.QueryRow(`SELECT mode FROM boitiers WHERE nom = 'Relais-06'`).Scan(&mode)
	if mode != agentproto.ModeLite {
		t.Fatalf("boitiers.mode = %q", mode)
	}
}

func TestPairingRefusesUnknownMode(t *testing.T) {
	_, srv := hubAppairage(t)
	if code, corps := pairWithMode(t, srv, "K7Q4-9MZT", "turbo"); code != http.StatusBadRequest {
		t.Fatalf("code %d : %s", code, corps)
	}
}

// pairWithMode pairs like a lite agent: no WireGuard key, the given mode.
func pairWithMode(t *testing.T, srv *httptest.Server, code, mode string) (int, []byte) {
	t.Helper()
	corps, _ := json.Marshal(agentproto.DemandeAppairage{
		Code: code, NomHote: "unifi-ctrl", VersionAgent: "1.4.0", Arch: "amd64", Mode: mode,
	})
	rep, err := http.Post(srv.URL+"/api/v1/pairing", "application/json", bytes.NewReader(corps))
	if err != nil {
		t.Fatal(err)
	}
	defer rep.Body.Close()
	b, _ := io.ReadAll(rep.Body)
	return rep.StatusCode, b
}

// TestPairingCodeModeMustMatch: a code created for a lite agent is refused
// to a full agent and the other way round, with a clear error, and stays
// usable by the right agent.
func TestPairingCodeModeMustMatch(t *testing.T) {
	d, srv := hubAppairage(t)
	creerCode(t, d.DB, "LITE-CODE", "Unifi-01", time.Now().Add(time.Hour))
	d.DB.Exec(`UPDATE codes_appairage SET mode = 'lite' WHERE nom = 'Unifi-01'`)

	code, corps := appairer(t, srv, "LITE-CODE")
	if code != http.StatusForbidden || !strings.Contains(string(corps), "lite agent") {
		t.Fatalf("full agent with a lite code: %d %s", code, corps)
	}
	code, corps = pairWithMode(t, srv, "K7Q4-9MZT", agentproto.ModeLite)
	if code != http.StatusForbidden || !strings.Contains(string(corps), "full agent") {
		t.Fatalf("lite agent with a box code: %d %s", code, corps)
	}
	var used int
	d.DB.QueryRow(`SELECT COUNT(*) FROM codes_appairage WHERE utilise_le IS NOT NULL`).Scan(&used)
	if used != 0 {
		t.Fatalf("%d code(s) consumed by a refused pairing", used)
	}
	var audit int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.pairing_mode_refused'`).Scan(&audit)
	if audit != 2 {
		t.Fatalf("%d audit entries for the refused pairings", audit)
	}
	if code, corps := pairWithMode(t, srv, "LITE-CODE", agentproto.ModeLite); code != http.StatusOK {
		t.Fatalf("lite agent with its code: %d %s", code, corps)
	}
	if code, corps := appairer(t, srv, "K7Q4-9MZT"); code != http.StatusOK {
		t.Fatalf("full agent with its code: %d %s", code, corps)
	}
}
