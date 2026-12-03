package systeme

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDemandeHostile : une demande mal formée ou hostile n'écrit rien sur
// le système et ne lance rien ; le résultat dit pourquoi.
func TestDemandeHostile(t *testing.T) {
	valide := func(modifier func(m map[string]any)) []byte {
		b, _ := json.Marshal(demandeType())
		var m map[string]any
		json.Unmarshal(b, &m)
		modifier(m)
		b, _ = json.Marshal(m)
		return b
	}
	cas := []struct {
		nom     string
		contenu []byte
	}{
		{"pas du JSON", []byte("PasswordAuthentication yes")},
		{"vide", []byte{}},
		{"champ en plus", valide(func(m map[string]any) { m["commande"] = "id" })},
		{"deux objets", append(valide(func(map[string]any) {}), []byte(`{"version":4}`)...)},
		{"version négative", valide(func(m map[string]any) { m["version"] = -1 })},
		{"web inconnu", valide(func(m map[string]any) { m["web_reseau_client"] = "oui" })},
		{"web vide", valide(func(m map[string]any) { m["web_reseau_client"] = "" })},
		{"fuseau inconnu", valide(func(m map[string]any) { m["fuseau"] = "Mars/Olympus" })},
		{"fuseau vide", valide(func(m map[string]any) { m["fuseau"] = "" })},
		{"fuseau remontant", valide(func(m map[string]any) { m["fuseau"] = "../../etc/shadow" })},
		{"fuseau avec ;", valide(func(m map[string]any) { m["fuseau"] = "Europe/Paris;id" })},
		{"ntp avec ;", valide(func(m map[string]any) { m["ntp"] = []string{"ntp.example.test;reboot"} })},
		{"ntp avec $()", valide(func(m map[string]any) { m["ntp"] = []string{"$(id).example.test"} })},
		{"ntp avec retour à la ligne", valide(func(m map[string]any) { m["ntp"] = []string{"a.example.test\nFallbackNTP=x"} })},
		{"ntp avec espace", valide(func(m map[string]any) { m["ntp"] = []string{"a.example.test b.example.test"} })},
		{"ntp vide", valide(func(m map[string]any) { m["ntp"] = []string{""} })},
		{"ntp trop long", valide(func(m map[string]any) { m["ntp"] = []string{strings.Repeat("a", 64) + ".example.test"} })},
		{"ntp trop nombreux", valide(func(m map[string]any) {
			m["ntp"] = strings.Split(strings.Repeat("ntp.example.test,", 9), ",")[:9]
		})},
		{"cidr invalide", valide(func(m map[string]any) { m["reseaux_prives"] = []string{"10.0.0.0/33"} })},
		{"cidr texte", valide(func(m map[string]any) { m["reseaux_prives"] = []string{"10.0.0.0/8; accept"} })},
		{"cidr sans masque", valide(func(m map[string]any) { m["reseaux_prives"] = []string{"10.1.2.3"} })},
		{"cidr public", valide(func(m map[string]any) { m["reseaux_prives"] = []string{"198.51.100.0/24"} })},
		{"cidr tout", valide(func(m map[string]any) { m["reseaux_prives"] = []string{"0.0.0.0/0"} })},
		{"cidr tout v6", valide(func(m map[string]any) { m["reseaux_prives"] = []string{"::/0"} })},
		{"cidr v4 dans v6", valide(func(m map[string]any) { m["reseaux_prives"] = []string{"::ffff:10.0.0.0/104"} })},
		{"trop gros", append(valide(func(map[string]any) {}), bytes.Repeat([]byte(" "), 64<<10)...)},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			dossier := deposer(t, c.contenu)
			racine := nouvelleRacine(t)
			x := &fauxExecuteur{}
			r, err := Appliquer(dossier, x, racine)
			if err != nil {
				t.Fatal(err)
			}
			if r.OK || r.Erreur == "" {
				t.Fatalf("demande acceptée : %+v", r)
			}
			if f := fichiers(t, racine); len(f) != 0 {
				t.Fatalf("fichiers écrits : %v", f)
			}
			if l := x.lances(); len(l) != 0 {
				t.Fatalf("commandes lancées : %v", l)
			}
			relu, ok, err := LireResultat(dossier)
			if !ok || err != nil || relu != r {
				t.Fatalf("résultat écrit %+v ok=%v %v, rendu %+v", relu, ok, err, r)
			}
		})
	}
}

// TestLienSymboliqueRefuse : demande.json remplacée par un lien (vers un
// fichier lisible par root seulement, par exemple) : refusée sans le suivre.
func TestLienSymboliqueRefuse(t *testing.T) {
	cible := filepath.Join(t.TempDir(), "ailleurs.json")
	b, _ := json.Marshal(demandeType())
	os.WriteFile(cible, b, 0o600)
	dossier := t.TempDir()
	os.MkdirAll(filepath.Join(dossier, "systeme"), 0o700)
	os.Symlink(cible, filepath.Join(dossier, FichierDemande))
	racine := nouvelleRacine(t)
	x := &fauxExecuteur{}
	r, err := Appliquer(dossier, x, racine)
	if err != nil || r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	if len(fichiers(t, racine)) != 0 || len(x.lances()) != 0 {
		t.Fatalf("appliquée : %v %v", fichiers(t, racine), x.lances())
	}

	// Dossier systeme/ remplacé par un lien : refusé aussi.
	dossier = t.TempDir()
	autre := t.TempDir()
	os.WriteFile(filepath.Join(autre, "demande.json"), b, 0o600)
	os.Symlink(autre, filepath.Join(dossier, "systeme"))
	if r, err := Appliquer(dossier, x, racine); err == nil && r.OK {
		t.Fatalf("dossier lien accepté : %+v", r)
	}
	if len(x.lances()) != 0 {
		t.Fatal("commandes lancées")
	}
	if _, err := os.Stat(filepath.Join(autre, "resultat.json")); err == nil {
		t.Fatal("résultat écrit à travers le lien")
	}
}

// TestDemandeEcrivableParTous : une demande que d'autres que son
// propriétaire peuvent modifier est refusée.
func TestDemandeEcrivableParTous(t *testing.T) {
	dossier := deposerDemande(t, demandeType())
	os.Chmod(filepath.Join(dossier, FichierDemande), 0o666)
	x := &fauxExecuteur{}
	r, err := Appliquer(dossier, x, nouvelleRacine(t))
	if err != nil || r.OK || len(x.lances()) != 0 {
		t.Fatalf("%+v %v %v", r, err, x.lances())
	}
}

func TestFuseauInconnu(t *testing.T) {
	d := demandeType()
	d.Fuseau = "Asia/Tokyo" // existe, mais hors de la liste
	dossier := deposerDemande(t, d)
	racine := nouvelleRacine(t)
	x := &fauxExecuteur{}
	r, _ := Appliquer(dossier, x, racine)
	if r.OK || !strings.Contains(r.Erreur, "fuseau") {
		t.Fatalf("%+v", r)
	}
	// Dans la liste, mais absent du système (tzdata) : refusé aussi.
	os.Remove(filepath.Join(racine, "usr/share/zoneinfo/Europe/Paris"))
	r, _ = Appliquer(deposerDemande(t, demandeType()), x, racine)
	if r.OK || !strings.Contains(r.Erreur, "fuseau") || len(x.lances()) != 0 {
		t.Fatalf("%+v %v", r, x.lances())
	}
}

func TestReseauxPrivesAcceptes(t *testing.T) {
	d := demandeType()
	d.ReseauxPrives = []string{"10.20.0.0/16", "100.64.1.0/24", "169.254.0.0/16", "fd12:3456::/48", "fe80::/10", "192.168.10.0/24"}
	r, err := Appliquer(deposerDemande(t, d), &fauxExecuteur{}, nouvelleRacine(t))
	if err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
}
