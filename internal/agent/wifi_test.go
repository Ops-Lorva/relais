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
	// Le Wi‑Fi d'install.sh est gardé dans wifi_local.json et prime
	// ensuite sur l'installation.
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
	// Valeurs refusées : WPA2 veut 8 à 63 caractères, un SSID de 1 à 32
	// octets.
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
	// Appairé : le Wi‑Fi ne se change plus sur le boîtier, même avant
	// les premiers réglages du hub.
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
	// Réglages de version 0 : rien du hub, rien ne change.
	if err := w.Appliquer(agentproto.Reglages{}); err != nil || w.Etat().Source != "hub" {
		t.Fatalf("%v %+v", err, w.Etat())
	}
	// Redémarrage : les réglages enregistrés du hub l'emportent sur le
	// Wi‑Fi local.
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
	// Un Wi‑Fi du hub invalide n'est pas posé.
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

// TestWifiApresRevocation : révoqué (agent.json renommé), le boîtier
// repasse au Wi‑Fi d'installation sans redémarrer, et ne reprend pas le
// Wi‑Fi du hub enregistré en redémarrant.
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
	// Redémarrage : les réglages du hub restent sur disque, mais ne
	// valent plus pour un boîtier non rattaché.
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

// TestWifiDesactive : coupé par le hub, le point d'accès n'est plus monté
// ni rallumé au démarrage (autoconnect no), sa connexion est gardée, la
// radio s'éteint ; réactivé, il remonte comme avant.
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
	// Redémarrage hors ligne : le dernier réglage reçu tient, le point
	// d'accès n'est ni posé ni activé.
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
	// Réactivé : remonté comme avant.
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

// TestWifiDesactiveRadioPartagee : une autre connexion Wi‑Fi active
// (posée hors de l'agent) garde la radio allumée.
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

// TestWifiDesactiveSansConnexion : coupé avant que le point d'accès
// n'existe, rien n'est créé et rien n'échoue.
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

// TestWifiDesactiveApresRevocation : révoqué, un boîtier au Wi‑Fi coupé
// remonte le Wi‑Fi d'installation, seul accès local pour le rattacher, et
// ne le recoupe pas en redémarrant.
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

// TestWifiSansInterface : sans interface Wi‑Fi wlan0, le point d'accès
// n'est ni posé ni activé (nmcli échouerait sur « No suitable device ») ;
// une erreur claire le dit, au démarrage comme après révocation.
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
