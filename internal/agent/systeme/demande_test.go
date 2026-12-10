package systeme

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEcrireDemande(t *testing.T) {
	dossier := t.TempDir()
	d := Demande{Version: 7, WebReseauClient: "technicien", SSHMotDePasse: true, Fuseau: "Europe/Paris",
		NTP: []string{"ntp.example.test"}, ReseauxPrives: []string{"192.0.2.0/24"}}
	if err := EcrireDemande(dossier, d); err != nil {
		t.Fatal(err)
	}
	chemin := filepath.Join(dossier, FichierDemande)
	info, err := os.Lstat(chemin)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if info, err := os.Stat(filepath.Dir(chemin)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("dossier systeme : %v %v", info, err)
	}
	b, _ := os.ReadFile(chemin)
	for _, attendu := range []string{`"version": 7`, `"web_reseau_client": "technicien"`, `"ssh_mot_de_passe": true`,
		`"fuseau": "Europe/Paris"`, `"ntp": [`, `"reseaux_prives": [`} {
		if !strings.Contains(string(b), attendu) {
			t.Errorf("%s absent de %s", attendu, b)
		}
	}
	var relue Demande
	if err := json.Unmarshal(b, &relue); err != nil || !reflect.DeepEqual(relue, d) {
		t.Fatalf("relue %+v %v", relue, err)
	}
	// Rewriting replaces in one go, without leaving a temporary file.
	d.Version = 8
	if err := EcrireDemande(dossier, d); err != nil {
		t.Fatal(err)
	}
	entrees, _ := os.ReadDir(filepath.Dir(chemin))
	if len(entrees) != 1 {
		t.Fatalf("entrées : %v", entrees)
	}
}

// TestEcrireDemandeNeSuitPasLeLien: a link placed instead of the request
// is replaced, its target stays intact.
func TestEcrireDemandeNeSuitPasLeLien(t *testing.T) {
	dossier := t.TempDir()
	cible := filepath.Join(t.TempDir(), "cible")
	os.WriteFile(cible, []byte("intact"), 0o600)
	os.MkdirAll(filepath.Join(dossier, "systeme"), 0o700)
	if err := os.Symlink(cible, filepath.Join(dossier, FichierDemande)); err != nil {
		t.Fatal(err)
	}
	if err := EcrireDemande(dossier, Demande{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cible); string(b) != "intact" {
		t.Fatalf("cible modifiée : %q", b)
	}
}

func TestLireResultat(t *testing.T) {
	dossier := t.TempDir()
	if _, ok, err := LireResultat(dossier); ok || err != nil {
		t.Fatalf("sans résultat : ok=%v %v", ok, err)
	}
	os.MkdirAll(filepath.Join(dossier, "systeme"), 0o700)
	os.WriteFile(filepath.Join(dossier, FichierResultat), []byte(`{"version":7,"ok":false,"erreur":"fuseau inconnu","quand":1796227200}`), 0o600)
	r, ok, err := LireResultat(dossier)
	if !ok || err != nil || r != (Resultat{Version: 7, Erreur: "fuseau inconnu", Quand: 1796227200}) {
		t.Fatalf("%+v ok=%v %v", r, ok, err)
	}
}

func TestExecuteurSysteme(t *testing.T) {
	var x Executeur = ExecuteurSysteme{}
	sortie, err := x.Lancer(context.Background(), "printf", "%s|%s", "a b", "$(id);")
	if err != nil || string(sortie) != "a b|$(id);" {
		t.Fatalf("%q %v", sortie, err)
	}
	if _, err := x.Lancer(context.Background(), "sh", "-c", "echo raté >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "raté") {
		t.Fatalf("erreur sans stderr : %v", err)
	}
}
