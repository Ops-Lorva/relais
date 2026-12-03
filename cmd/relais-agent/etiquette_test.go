package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent"
	etiq "github.com/Ops-Lorva/relais/internal/agent/etiquette"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestEtiquetteCertificatPuisPDF(t *testing.T) {
	dossier := t.TempDir()
	inst := filepath.Join(dossier, "installation.json")
	b, _ := json.Marshal(agent.Installation{WifiSSID: "Relais-04", WifiMdp: "x7Kp-29qa"})
	if err := os.WriteFile(inst, b, 0o600); err != nil {
		t.Fatal(err)
	}
	remplacer(t, &cheminInstallation, inst)

	var out bytes.Buffer
	if err := lancer([]string{"etiquette", "--certificat"}, &out, dossier); err != nil {
		t.Fatal(err)
	}
	empreinte, err := etiq.EmpreinteCertificat(dossier)
	if err != nil || !strings.Contains(out.String(), empreinte) {
		t.Fatalf("%q %v", out.String(), err)
	}
	avant, _ := os.ReadFile(filepath.Join(dossier, etiq.FichierCertificat))
	if err := lancer([]string{"etiquette", "--certificat"}, &bytes.Buffer{}, dossier); err != nil {
		t.Fatal(err)
	}
	if apres, _ := os.ReadFile(filepath.Join(dossier, etiq.FichierCertificat)); !bytes.Equal(avant, apres) {
		t.Fatal("certificat réécrit")
	}

	pdf := filepath.Join(dossier, "etiquette.pdf")
	if err := lancer([]string{"etiquette", "--pdf", pdf, "--langue", "en", "--format", "62x100"}, &bytes.Buffer{}, dossier); err != nil {
		t.Fatal(err)
	}
	contenu, err := os.ReadFile(pdf)
	if err != nil || !bytes.HasPrefix(contenu, []byte("%PDF-1.4")) || !bytes.Contains(contenu, []byte("(Relais-04)")) || !bytes.Contains(contenu, []byte("(Password)")) {
		t.Fatalf("%v", err)
	}
	// Jamais d'écrasement.
	if err := lancer([]string{"etiquette", "--pdf", pdf}, &bytes.Buffer{}, dossier); err == nil {
		t.Fatal("étiquette écrasée")
	}

	// Rattaché : le Wi‑Fi du hub remplace celui de l'installation.
	r, _ := json.Marshal(agentproto.Reglages{Version: 3, WifiNom: "Relais-Hub", WifiMotDePasse: "mdp-du-hub"})
	if err := os.WriteFile(filepath.Join(dossier, "reglages.json"), r, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := lancer([]string{"etiquette", "--pdf", "-"}, &out, dossier); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "(Relais-Hub)") || !strings.Contains(out.String(), "(Mot de passe)") {
		t.Fatal("Wi‑Fi du hub absent")
	}
}

func TestEtiquetteSansWifi(t *testing.T) {
	remplacer(t, &cheminInstallation, filepath.Join(t.TempDir(), "absent.json"))
	if err := lancer([]string{"etiquette", "--pdf", "-"}, &bytes.Buffer{}, t.TempDir()); err == nil {
		t.Fatal("étiquette sans Wi‑Fi")
	}
	if err := lancer([]string{"etiquette"}, &bytes.Buffer{}, t.TempDir()); err == nil {
		t.Fatal("ni --certificat ni --pdf accepté")
	}
}
