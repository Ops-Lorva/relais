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

// TestInstallationIllisible : sans installation.json lisible (valeurs à
// zéro) ou avec des valeurs inconnues, les valeurs sûres : pas de SSH par
// mot de passe, pas de page web depuis le réseau client, UTC.
func TestInstallationIllisible(t *testing.T) {
	for _, inst := range []Installation{{}, {WebReseauClient: "tous", Fuseau: ""}} {
		dossier := t.TempDir()
		if _, err := AppliquerReglages(dossier, agentproto.Reglages{}, inst); err != nil {
			t.Fatal(err)
		}
		d := lireDemande(t, dossier)
		if d.SSHMotDePasse || d.WebReseauClient != "non" || d.Fuseau != "UTC" || d.Version != 0 {
			t.Fatalf("%+v", d)
		}
	}
}
