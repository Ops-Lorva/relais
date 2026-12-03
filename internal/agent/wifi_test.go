package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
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
