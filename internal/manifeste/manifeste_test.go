package manifeste

import (
	"slices"
	"strings"
	"testing"
)

// exempleSpec is the relais.yaml of spec 7.1, with a version.
const exempleSpec = `# relais.yaml
nom: Mettre à jour l'IOS
description: Copie l'image, vérifie, règle le démarrage et redémarre.
version: 1.0.0
public: client           # client | technicien
besoin: [equipement]     # equipement (console ou SSH) | console | reseau | aucun
parametres:
  - id: image
    type: fichier        # voir 7.1 bis pour tous les types
    libelle: Image à installer
etapes:                  # affichées comme voyants en mode client
  - Équipement détecté
  - Image compatible
  - Copie et vérification
  - Redémarrage
  - Équipement revenu
duree_max: 45m
executable: run.sh
`

func TestManifesteSpec(t *testing.T) {
	m, err := Lire([]byte(exempleSpec))
	if err != nil {
		t.Fatal(err)
	}
	if m.Nom != "Mettre à jour l'IOS" || m.Public != "client" || m.Executable != "run.sh" || m.DureeMax != "45m" || m.Version != "1.0.0" {
		t.Errorf("manifeste lu : %+v", m)
	}
	if len(m.Etapes) != 5 {
		t.Errorf("étapes : %d, 5 attendues", len(m.Etapes))
	}
	if len(m.Parametres) != 1 || m.Parametres[0].ID != "image" || m.Parametres[0].Type != "fichier" {
		t.Errorf("paramètres : %+v", m.Parametres)
	}
	if len(m.Besoin) != 1 || m.Besoin[0] != "equipement" {
		t.Errorf("besoin : %v", m.Besoin)
	}
}

func TestManifesteFormulaire(t *testing.T) {
	y := `nom: Reset ports PoE
public: technicien
besoin: [console]
executable: run.sh
version: 0.2
parametres:
  - id: acces
    type: identifiant
    libelle: Identifiant de l'équipement
    requis: true
  - id: ports
    type: choix
    source: interfaces
    filtre: poe
    multiple: true
    libelle: Ports
  - id: vitesse
    type: choix
    options: [lent, rapide]
  - id: delai
    type: nombre
    min: 1
    max: 60
    defaut: 5
  - id: redemarrer
    type: case
    libelle: Redémarrer après
    defaut: false
`
	m, err := Lire([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.2" {
		t.Errorf("version %q, 0.2 attendue", m.Version)
	}
	p := m.Parametres
	if !p[0].Requis || !p[1].Multiple || p[1].Source != "interfaces" || p[1].Filtre != "poe" || len(p[2].Options) != 2 {
		t.Errorf("paramètres : %+v", p)
	}
	if p[3].Min == nil || *p[3].Min != 1 || p[3].Max == nil || *p[3].Max != 60 {
		t.Errorf("bornes : %+v", p[3])
	}
	if p[4].Defaut != false {
		t.Errorf("défaut : %#v", p[4].Defaut)
	}
}

func TestManifesteErreurs(t *testing.T) {
	cas := []struct {
		nom, avant, apres, attendu string
	}{
		{"public", "public: client", "public: tous", "public"},
		{"type", "type: fichier", "type: date", "type inconnu"},
		{"choix", "type: fichier", "type: choix", "options"},
		{"source", "type: fichier", "type: choix\n    source: disques", "source"},
		{"besoin", "besoin: [equipement]", "besoin: [imprimante]", "besoin"},
		{"executable", "executable: run.sh", "executable: ../run.sh", "executable"},
		{"sans nom", "nom: Mettre à jour l'IOS", "", "nom"},
		{"durée", "duree_max: 45m", "duree_max: longtemps", "duree_max"},
		// The id becomes a RELAIS_PARAM_<ID> variable: lowercase, digits and "_",
		// a letter first.
		{"id variable", "- id: image", "- id: image-ios", "id"},
		{"id réservé", "- id: image", "- id: _destination", "id"},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			y := strings.Replace(exempleSpec, c.avant, c.apres, 1)
			_, err := Lire([]byte(y))
			if err == nil || !strings.Contains(err.Error(), c.attendu) {
				t.Fatalf("erreur %v, %q attendu", err, c.attendu)
			}
		})
	}
}

// TestManifesteExecutableParDefaut: without "executable", run.sh
// (docs/en/scripts.md); its presence is checked by whoever reads the
// archive.
func TestManifesteExecutableParDefaut(t *testing.T) {
	m, err := Lire([]byte(strings.Replace(exempleSpec, "executable: run.sh", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if m.Executable != "run.sh" {
		t.Fatalf("executable %q, run.sh attendu", m.Executable)
	}
}

func TestManifesteErreursJointes(t *testing.T) {
	y := strings.Replace(strings.Replace(exempleSpec, "public: client", "public: tous", 1), "type: fichier", "type: date", 1)
	_, err := Lire([]byte(y))
	if err == nil || !strings.Contains(err.Error(), "public") || !strings.Contains(err.Error(), "type inconnu") {
		t.Fatalf("erreur %v : les deux champs fautifs attendus", err)
	}
}

func TestManifesteIllisible(t *testing.T) {
	if _, err := Lire([]byte("nom: [")); err == nil {
		t.Fatal("YAML invalide accepté")
	}
}

// TestManifesteDepose: depose: true announces that the script drops files
// (relais_deposer); the form then offers "Ranger le résultat dans".
// Absent: false.
func TestManifesteDepose(t *testing.T) {
	m, err := Lire([]byte(exempleSpec))
	if err != nil || m.Depose {
		t.Fatalf("sans depose : %v, %v", m.Depose, err)
	}
	m, err = Lire([]byte(exempleSpec + "depose: true\n"))
	if err != nil || !m.Depose {
		t.Fatalf("depose: true : %v, %v", m.Depose, err)
	}
}

// TestComparerVersions: numeric X.Y.Z; a pre-release precedes the
// version.
func TestComparerVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		r    int
	}{
		{"1.10.0", "1.2.0", 1}, {"1.2.0", "1.10.0", -1}, {"1.0.0", "1.0.0", 0}, {"2.0", "1.9.9", 1},
		{"1.0.0-rc.1", "1.0.0", -1}, {"1.0.0", "1.0.0-rc.1", 1}, {"0.2", "0.2.0", 0},
	} {
		if r := ComparerVersions(c.a, c.b); r != c.r {
			t.Errorf("ComparerVersions(%q, %q) = %d, %d attendu", c.a, c.b, r, c.r)
		}
	}
}

// TestRoleRetire: inventaire-stockage, which no screen uses, is no longer
// a known role. An already recorded (signed) script that carries it is
// still read, without that role; the import refuses it with a clear
// message.
func TestRoleRetire(t *testing.T) {
	if slices.Contains(RolesConnus, "inventaire-stockage") {
		t.Fatal("rôle retiré encore connu")
	}
	m, err := Lire([]byte(exempleSpec + "roles: [inventaire, inventaire-stockage]\nfamilles: [cisco-ios]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Roles, []string{RoleInventaire}) {
		t.Fatalf("roles %v", m.Roles)
	}
	if err := m.RolesRetires(); err == nil || !strings.Contains(err.Error(), `"inventaire-stockage" retiré`) {
		t.Fatalf("import : %v", err)
	}
	if m, _ := Lire([]byte(exempleSpec + "roles: [inventaire]\nfamilles: [cisco-ios]\n")); m.RolesRetires() != nil {
		t.Fatal("rôle connu refusé")
	}
}

// TestRolesValides: roles and familles are closed lists (milestone 6,
// decision 4); a role requires at least one family.
func TestRolesValides(t *testing.T) {
	m, err := Lire([]byte(exempleSpec + "roles: [inventaire, sauvegarde-config]\nfamilles: [cisco-ios, cisco-iosxe]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Roles, []string{RoleInventaire, RoleSauvegardeConfig}) || !slices.Equal(m.Familles, []string{"cisco-ios", "cisco-iosxe"}) {
		t.Fatalf("roles %v, familles %v", m.Roles, m.Familles)
	}
	if !m.ARole(RoleInventaire) || m.ARole("inventaire-stockage") || !m.PourFamille("cisco-iosxe") || m.PourFamille("juniper") {
		t.Error("ARole / PourFamille")
	}
	// Families alone: allowed (script meant for a family, without a role).
	if _, err := Lire([]byte(exempleSpec + "familles: [cisco-ios]\n")); err != nil {
		t.Errorf("familles sans rôle : %v", err)
	}
	// Without role or family: nothing.
	if m, err := Lire([]byte(exempleSpec)); err != nil || len(m.Roles) != 0 || len(m.Familles) != 0 {
		t.Errorf("sans rôle : %v, %v", m.Roles, err)
	}
	cas := []struct{ nom, ajout, attendu string }{
		{"rôle inconnu", "roles: [sauvegarde]\nfamilles: [cisco-ios]\n", "roles"},
		{"famille inconnue", "roles: [inventaire]\nfamilles: [juniper]\n", "familles"},
		{"rôle sans famille", "roles: [sauvegarde-config]\n", "familles"},
		{"rôle en double", "roles: [inventaire, inventaire]\nfamilles: [cisco-ios]\n", "roles"},
		{"famille en double", "familles: [cisco-ios, cisco-ios]\n", "familles"},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			_, err := Lire([]byte(exempleSpec + c.ajout))
			if err == nil || !strings.Contains(err.Error(), c.attendu) {
				t.Fatalf("erreur %v, %q attendu", err, c.attendu)
			}
		})
	}
}

// TestParametreInterfaceDuBoitier: "boitier: true" on an interface-type
// parameter asks for a network interface of the box; on another type, it
// is refused.
func TestParametreInterfaceDuBoitier(t *testing.T) {
	y := strings.Replace(exempleSpec, "    type: fichier", "    type: interface\n    boitier: true\n    multiple: true", 1)
	m, err := Lire([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if p := m.Parametres[0]; !p.Boitier || !p.InterfaceDuBoitier() {
		t.Errorf("paramètre : %+v", p)
	}
	_, err = Lire([]byte(strings.Replace(exempleSpec, "    type: fichier", "    type: texte\n    boitier: true", 1)))
	if err == nil || !strings.Contains(err.Error(), "boitier") {
		t.Errorf("boitier sur un texte : %v", err)
	}
}
