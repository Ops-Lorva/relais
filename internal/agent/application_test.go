package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestLireInstallation fige les clés écrites par deploy/install.sh.
func TestLireInstallation(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "installation.json")
	os.WriteFile(chemin, []byte(`{
  "wifi_ssid": "Relais-04",
  "wifi_mdp": "mot-de-passe-wifi",
  "fuseau": "Europe/Paris",
  "ssh_mot_de_passe": true,
  "web_reseau_client": "technicien"
}
`), 0o640)
	inst, err := LireInstallation(chemin)
	attendu := Installation{WifiSSID: "Relais-04", WifiMdp: "mot-de-passe-wifi", Fuseau: "Europe/Paris", SSHMotDePasse: true, WebReseauClient: "technicien"}
	if err != nil || inst != attendu {
		t.Fatalf("%+v %v", inst, err)
	}
	if _, err := LireInstallation(filepath.Join(t.TempDir(), "absent.json")); !os.IsNotExist(err) {
		t.Fatalf("fichier absent : %v", err)
	}
}

func TestLireReglages(t *testing.T) {
	dossier := t.TempDir()
	if r, err := LireReglages(dossier); err != nil || r.Version != 0 {
		t.Fatalf("sans réglages : %+v %v", r, err)
	}
	if err := StockerReglages(dossier, agentproto.Reglages{Version: 7, Fuseau: "UTC"}); err != nil {
		t.Fatal(err)
	}
	if r, err := LireReglages(dossier); err != nil || r.Version != 7 || r.Fuseau != "UTC" {
		t.Fatalf("%+v %v", r, err)
	}
}
