package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	if err := lancer([]string{"version"}, &out, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), agent.Version) {
		t.Fatalf("%q", out.String())
	}
}

func TestCommandeInconnue(t *testing.T) {
	if err := lancer([]string{"danser"}, &bytes.Buffer{}, t.TempDir()); err == nil {
		t.Fatal("commande inconnue acceptée")
	}
}

func TestServiceNonAppaire(t *testing.T) {
	err := lancer(nil, &bytes.Buffer{}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "appairer") {
		t.Fatalf("%v", err)
	}
}

func TestAppairerGardeLesPorts(t *testing.T) {
	var recu agentproto.DemandeAppairage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&recu)
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{BoitierID: 6, Nom: "Relais-06", JetonAgent: "neuf", URLAgent: "wss://hub.example.test/agent/v1"})
	}))
	defer srv.Close()
	dir := t.TempDir()
	chemin := filepath.Join(dir, "agent.json")
	if err := agentclient.EcrireEtat(chemin, agentclient.EtatLocal{Jeton: "ancien", Ports: map[string]string{"/dev/ttyACM0": "console2"}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := lancer([]string{"appairer", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, &out, dir); err != nil {
		t.Fatal(err)
	}
	if recu.Code != "K7Q4-9MZT" || recu.NomHote != "relais-06" || recu.CleWGPublique == "" || recu.Arch == "" {
		t.Fatalf("demande %+v", recu)
	}
	e, ok, err := agentclient.LireEtat(chemin)
	if err != nil || !ok || e.Jeton != "neuf" || e.BoitierID != 6 || e.URLAgent != "wss://hub.example.test/agent/v1" || e.CleWGPrivee == "" || e.Ports["/dev/ttyACM0"] != "console2" {
		t.Fatalf("%+v ok=%v err=%v", e, ok, err)
	}
	if !strings.Contains(out.String(), "Relais-06") {
		t.Fatalf("%q", out.String())
	}
}

func TestAppairerSansCode(t *testing.T) {
	if err := lancer([]string{"appairer", "--hub", "https://hub.example.test"}, &bytes.Buffer{}, t.TempDir()); err == nil {
		t.Fatal("appairage sans code accepté")
	}
}
