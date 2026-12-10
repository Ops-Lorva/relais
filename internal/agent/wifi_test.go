package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

var instWifi = Installation{WifiSSID: "Relais-07", WifiMdp: "mot-de-passe-local"}

func TestWifiLocalAvantRattachement(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	w := NouveauWifi(dossier, n)
	if w.Etat() != nil {
		t.Fatal("état avant montage")
	}
	if err := w.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	s := n.specs[nm.NomWifi]
	if s.SSID != "Relais-07" || s.MotDePasse != "mot-de-passe-local" || s.Mode != "partage" || !s.Auto {
		t.Fatalf("spec %+v", s)
	}
	if !slices.Contains(n.activesTriees(), nm.NomWifi) {
		t.Fatal("point d'accès non activé")
	}
	n.clients = 2
	if e := w.Etat(); e == nil || *e != (agentproto.EtatWifi{SSID: "Relais-07", Source: "local", Clients: 2, Actif: true}) {
		t.Fatalf("état %+v", e)
	}
	// install.sh's Wi‑Fi is kept in wifi_local.json and then takes precedence
	// over the installation.
	if err := w.ChangerLocal("Atelier", "autre-mot-de-passe"); err != nil {
		t.Fatal(err)
	}
	w2 := NouveauWifi(dossier, n)
	if err := w2.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	if e := w2.Etat(); e.SSID != "Atelier" || e.Source != "local" {
		t.Fatalf("état %+v", e)
	}
	b, _ := os.ReadFile(filepath.Join(dossier, fichierWifiLocal))
	var l wifiLocal
	if json.Unmarshal(b, &l) != nil || l.SSID != "Atelier" {
		t.Fatalf("wifi_local.json %s", b)
	}
	if info, _ := os.Stat(filepath.Join(dossier, fichierWifiLocal)); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	// Refused values: WPA2 wants 8 to 63 characters, an SSID 1 to 32 bytes.
	for _, c := range [][2]string{{"", "mot-de-passe"}, {"x", "court"}, {string(make([]byte, 33)), "mot-de-passe"}, {"a\nb", "mot-de-passe"}} {
		if err := w2.ChangerLocal(c[0], c[1]); !errors.Is(err, ErrWifiInvalide) {
			t.Errorf("%q accepté : %v", c, err)
		}
	}
}

func TestWifiLectureSeule(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	w := NouveauWifi(dossier, n)
	if err := w.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	// Paired: the Wi‑Fi can no longer be changed on the box, even before the
	// hub's first settings.
	os.WriteFile(filepath.Join(dossier, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600)
	if err := w.ChangerLocal("Autre", "mot-de-passe"); !errors.Is(err, ErrGereParLeHub) {
		t.Fatalf("%v", err)
	}
	if n.specs[nm.NomWifi].SSID != "Relais-07" {
		t.Fatal("Wi‑Fi changé")
	}
}

func TestWifiDuHub(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	w := NouveauWifi(dossier, n)
	if err := w.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dossier, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600)
	r := agentproto.Reglages{Version: 3, WifiNom: "Relais", WifiMotDePasse: "mot-de-passe-du-hub"}
	if err := w.Appliquer(r); err != nil {
		t.Fatal(err)
	}
	if s := n.specs[nm.NomWifi]; s.SSID != "Relais" || s.MotDePasse != "mot-de-passe-du-hub" {
		t.Fatalf("spec %+v", s)
	}
	if e := w.Etat(); e.SSID != "Relais" || e.Source != "hub" || !e.Actif {
		t.Fatalf("état %+v", e)
	}
	// Version 0 settings: nothing from the hub, nothing changes.
	if err := w.Appliquer(agentproto.Reglages{}); err != nil || w.Etat().Source != "hub" {
		t.Fatalf("%v %+v", err, w.Etat())
	}
	// Restart: the hub's recorded settings win over the local Wi‑Fi.
	if err := StockerReglages(dossier, r); err != nil {
		t.Fatal(err)
	}
	w2 := NouveauWifi(dossier, n)
	if err := w2.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	if e := w2.Etat(); e.SSID != "Relais" || e.Source != "hub" {
		t.Fatalf("état %+v", e)
	}
	// An invalid hub Wi‑Fi is not set.
	if err := w2.Appliquer(agentproto.Reglages{Version: 4, WifiNom: "Relais", WifiMotDePasse: "court"}); !errors.Is(err, ErrWifiInvalide) {
		t.Fatalf("%v", err)
	}
	if n.specs[nm.NomWifi].MotDePasse != "mot-de-passe-du-hub" {
		t.Fatal("Wi‑Fi invalide posé")
	}
}

func TestWifiSansInstallation(t *testing.T) {
	w := NouveauWifi(t.TempDir(), nouveauFauxNM())
	if err := w.Demarrer(context.Background(), Installation{}); err == nil {
		t.Fatal("point d'accès monté sans Wi‑Fi")
	}
	if w.Etat() != nil {
		t.Fatal("état sans Wi‑Fi")
	}
}

// TestWifiApresRevocation: revoked (agent.json renamed), the box goes
// back to the installation Wi‑Fi without rebooting, and does not take
// the recorded hub Wi‑Fi back when restarting.
func TestWifiApresRevocation(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	ctx, fin := context.WithCancel(context.Background())
	defer fin()
	w := NouveauWifi(dossier, n)
	w.pas = 10 * time.Millisecond
	if err := w.Demarrer(ctx, instWifi); err != nil {
		t.Fatal(err)
	}
	etat := filepath.Join(dossier, "agent.json")
	os.WriteFile(etat, []byte(`{"jeton":"secret"}`), 0o600)
	r := agentproto.Reglages{Version: 3, WifiNom: "Relais", WifiMotDePasse: "mot-de-passe-du-hub"}
	if err := StockerReglages(dossier, r); err != nil {
		t.Fatal(err)
	}
	if err := w.Appliquer(r); err != nil || w.Etat().Source != "hub" {
		t.Fatalf("%v %+v", err, w.Etat())
	}
	if err := agentclient.Revoquer(etat, time.Now()); err != nil {
		t.Fatal(err)
	}
	for limite := time.Now().Add(5 * time.Second); w.Etat().Source != "local"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limite) {
			t.Fatalf("Wi‑Fi du hub gardé après révocation : %+v", w.Etat())
		}
	}
	n.mu.Lock()
	s := n.specs[nm.NomWifi]
	n.mu.Unlock()
	if s.SSID != "Relais-07" || s.MotDePasse != "mot-de-passe-local" || !slices.Contains(n.activesTriees(), nm.NomWifi) {
		t.Fatalf("spec %+v", s)
	}
	// Restart: the hub's settings stay on disk, but no longer apply to a box
	// that is not attached.
	w2 := NouveauWifi(dossier, n)
	if err := w2.Demarrer(ctx, instWifi); err != nil {
		t.Fatal(err)
	}
	if err := w2.Appliquer(r); err != nil {
		t.Fatal(err)
	}
	if e := w2.Etat(); e.SSID != "Relais-07" || e.Source != "local" {
		t.Fatalf("état %+v", e)
	}
}

// TestWifiDesactive: turned off by the hub, the access point is no longer
// brought up nor switched back on at boot (autoconnect no), its
// connection is kept, the radio goes off; re-enabled, it comes back up as
// before.
func TestWifiDesactive(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	w := NouveauWifi(dossier, n)
	if err := w.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dossier, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600)
	r := agentproto.Reglages{Version: 3, WifiNom: "Relais", WifiMotDePasse: "mot-de-passe-du-hub"}
	if err := w.Appliquer(r); err != nil {
		t.Fatal(err)
	}
	r.Version, r.WifiDesactive = 4, true
	if err := w.Appliquer(r); err != nil {
		t.Fatal(err)
	}
	s, garde := n.specs[nm.NomWifi]
	if !garde || s.Auto || slices.Contains(n.activesTriees(), nm.NomWifi) || !n.radioEteinte {
		t.Fatalf("coupé : gardée %v, spec %+v, actives %v, radio éteinte %v", garde, s, n.activesTriees(), n.radioEteinte)
	}
	if e := w.Etat(); e == nil || *e != (agentproto.EtatWifi{SSID: "Relais", Source: "hub", Desactive: true}) {
		t.Fatalf("état %+v", e)
	}
	// Offline restart: the last setting received holds, the access point is
	// neither set up nor activated.
	if err := StockerReglages(dossier, r); err != nil {
		t.Fatal(err)
	}
	n.journal = nil
	w2 := NouveauWifi(dossier, n)
	if err := w2.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	for _, j := range n.journal {
		if j == "poser "+nm.NomWifi || j == "activer "+nm.NomWifi {
			t.Fatalf("point d'accès remonté au démarrage : %v", n.journal)
		}
	}
	if n.auto(nm.NomWifi) || !n.radioEteinte {
		t.Fatalf("redémarrage : %v", n.journal)
	}
	if e := w2.Etat(); e == nil || !e.Desactive || e.Actif {
		t.Fatalf("état %+v", e)
	}
	// Re-enabled: brought back up as before.
	r.Version, r.WifiDesactive = 5, false
	if err := w2.Appliquer(r); err != nil {
		t.Fatal(err)
	}
	if !n.auto(nm.NomWifi) || !slices.Contains(n.activesTriees(), nm.NomWifi) || n.radioEteinte {
		t.Fatalf("réactivé : %v", n.journal)
	}
	if e := w2.Etat(); *e != (agentproto.EtatWifi{SSID: "Relais", Source: "hub", Actif: true}) {
		t.Fatalf("état %+v", e)
	}
}

// TestWifiDesactiveRadioPartagee: another active Wi‑Fi connection (set up
// outside the agent) keeps the radio on.
func TestWifiDesactiveRadioPartagee(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	w := NouveauWifi(dossier, n)
	if err := w.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dossier, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600)
	n.mu.Lock()
	n.etrangeres["u-wlan1"] = nm.Connexion{Nom: "atelier", UUID: "u-wlan1", Type: "802-11-wireless", Interface: "wlan1"}
	n.actives["u-wlan1"] = true
	n.mu.Unlock()
	if err := w.Appliquer(agentproto.Reglages{Version: 4, WifiNom: "Relais", WifiMotDePasse: "mot-de-passe-du-hub", WifiDesactive: true}); err != nil {
		t.Fatal(err)
	}
	if n.radioEteinte || slices.Contains(n.activesTriees(), nm.NomWifi) || !slices.Contains(n.activesTriees(), "u-wlan1") {
		t.Fatalf("radio éteinte %v, actives %v", n.radioEteinte, n.activesTriees())
	}
}

// TestWifiDesactiveSansConnexion: turned off before the access point
// exists, nothing is created and nothing fails.
func TestWifiDesactiveSansConnexion(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	os.WriteFile(filepath.Join(dossier, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600)
	if err := StockerReglages(dossier, agentproto.Reglages{Version: 4, WifiNom: "Relais", WifiMotDePasse: "mot-de-passe-du-hub", WifiDesactive: true}); err != nil {
		t.Fatal(err)
	}
	w := NouveauWifi(dossier, n)
	if err := w.Demarrer(context.Background(), instWifi); err != nil {
		t.Fatal(err)
	}
	if _, ok := n.specs[nm.NomWifi]; ok {
		t.Fatalf("point d'accès créé : %v", n.journal)
	}
	if e := w.Etat(); e == nil || !e.Desactive || e.Source != "hub" {
		t.Fatalf("état %+v", e)
	}
}

// TestWifiDesactiveApresRevocation: revoked, a box with its Wi‑Fi turned
// off brings back up the installation Wi‑Fi, the only local access to
// attach it, and does not turn it off again when restarting.
func TestWifiDesactiveApresRevocation(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	ctx, fin := context.WithCancel(context.Background())
	defer fin()
	w := NouveauWifi(dossier, n)
	w.pas = 10 * time.Millisecond
	if err := w.Demarrer(ctx, instWifi); err != nil {
		t.Fatal(err)
	}
	etat := filepath.Join(dossier, "agent.json")
	os.WriteFile(etat, []byte(`{"jeton":"secret"}`), 0o600)
	r := agentproto.Reglages{Version: 3, WifiNom: "Relais", WifiMotDePasse: "mot-de-passe-du-hub", WifiDesactive: true}
	if err := StockerReglages(dossier, r); err != nil {
		t.Fatal(err)
	}
	if err := w.Appliquer(r); err != nil || !w.Etat().Desactive {
		t.Fatalf("%v %+v", err, w.Etat())
	}
	if err := agentclient.Revoquer(etat, time.Now()); err != nil {
		t.Fatal(err)
	}
	for limite := time.Now().Add(5 * time.Second); w.Etat().Source != "local"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limite) {
			t.Fatalf("Wi‑Fi coupé gardé après révocation : %+v", w.Etat())
		}
	}
	n.mu.Lock()
	s, eteinte := n.specs[nm.NomWifi], n.radioEteinte
	n.mu.Unlock()
	if s.SSID != "Relais-07" || !s.Auto || eteinte || !slices.Contains(n.activesTriees(), nm.NomWifi) {
		t.Fatalf("spec %+v, radio éteinte %v", s, eteinte)
	}
	if e := w.Etat(); e.Desactive || !e.Actif {
		t.Fatalf("état %+v", e)
	}
	w2 := NouveauWifi(dossier, n)
	if err := w2.Demarrer(ctx, instWifi); err != nil {
		t.Fatal(err)
	}
	if err := w2.Appliquer(r); err != nil {
		t.Fatal(err)
	}
	if e := w2.Etat(); e.Desactive || !e.Actif || e.Source != "local" {
		t.Fatalf("état %+v", e)
	}
}

// TestWifiSansInterface: without a wlan0 Wi‑Fi interface, the access
// point is neither set up nor activated (nmcli would fail on "No suitable
// device"); a clear error says so, at startup as after revocation.
func TestWifiSansInterface(t *testing.T) {
	dossier, n := t.TempDir(), nouveauFauxNM()
	n.sansWifi = true
	ctx, fin := context.WithCancel(context.Background())
	defer fin()
	w := NouveauWifi(dossier, n)
	w.pas = 10 * time.Millisecond
	if err := w.Demarrer(ctx, instWifi); !errors.Is(err, ErrSansInterfaceWifi) {
		t.Fatalf("démarrage : %v", err)
	}
	etat := filepath.Join(dossier, "agent.json")
	os.WriteFile(etat, []byte(`{"jeton":"secret"}`), 0o600)
	r := agentproto.Reglages{Version: 3, WifiNom: "Relais", WifiMotDePasse: "mot-de-passe-du-hub"}
	if err := w.Appliquer(r); !errors.Is(err, ErrSansInterfaceWifi) {
		t.Fatalf("réglages du hub : %v", err)
	}
	if err := agentclient.Revoquer(etat, time.Now()); err != nil {
		t.Fatal(err)
	}
	for limite := time.Now().Add(5 * time.Second); w.Etat().Source != "local"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limite) {
			t.Fatalf("pas repassé au Wi‑Fi local : %+v", w.Etat())
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.specs) != 0 || len(n.actives) != 0 {
		t.Fatalf("nmcli appelé sans interface : %v %v", n.specs, n.actives)
	}
	if e := w.Etat(); e.Actif {
		t.Fatalf("état %+v", e)
	}
}
