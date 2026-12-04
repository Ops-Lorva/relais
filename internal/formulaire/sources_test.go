package formulaire

import (
	"slices"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/lignes"
)

// interfacesLues : un switch d'accès lu par l'inventaire (valeurs IOS).
var interfacesLues = []Interface{
	{Nom: "Gi1/0/1", Etat: "connected", Mode: "access", VLAN: "30", PoE: "on", Description: "Caméra hall"},
	{Nom: "Gi1/0/2", Etat: "notconnect", Mode: "access", VLAN: "30", PoE: "off"},
	{Nom: "Gi1/0/3", Etat: "connected", Mode: "access", VLAN: "10", PoE: "auto", Description: "Borne Wi-Fi"},
	{Nom: "Gi1/0/48", Etat: "connected", Mode: "trunk", VLAN: "1"},
}

func noms(l []Option) []string {
	var n []string
	for _, o := range l {
		n = append(n, o.Valeur)
	}
	return n
}

// TestFiltrePoe : « poe » garde les ports PoE ; les filtres se cumulent
// par virgule ; le libellé porte la description et l'état.
func TestFiltrePoe(t *testing.T) {
	if n := noms(OptionsInterfaces(interfacesLues, "poe")); !slices.Equal(n, []string{"Gi1/0/1", "Gi1/0/3"}) {
		t.Errorf("poe : %v", n)
	}
	if n := noms(OptionsInterfaces(interfacesLues, "poe, actifs")); !slices.Equal(n, []string{"Gi1/0/1", "Gi1/0/3"}) {
		t.Errorf("poe, actifs : %v", n)
	}
	if n := noms(OptionsInterfaces(interfacesLues, "actifs")); !slices.Equal(n, []string{"Gi1/0/1", "Gi1/0/3", "Gi1/0/48"}) {
		t.Errorf("actifs : %v", n)
	}
	if n := noms(OptionsInterfaces(interfacesLues, "trunk")); !slices.Equal(n, []string{"Gi1/0/48"}) {
		t.Errorf("trunk : %v", n)
	}
	if n := noms(OptionsInterfaces(interfacesLues, "acces")); len(n) != 3 {
		t.Errorf("acces : %v", n)
	}
	if n := noms(OptionsInterfaces(interfacesLues, "")); len(n) != 4 {
		t.Errorf("sans filtre : %v", n)
	}
	if n := OptionsInterfaces(interfacesLues, "inconnu"); len(n) != 0 {
		t.Errorf("filtre inconnu : %v", n)
	}
	o := OptionsInterfaces(interfacesLues, "poe")[0]
	if o.Libelle != "Gi1/0/1 · Caméra hall · connected" {
		t.Errorf("libellé %q", o.Libelle)
	}
}

// TestFiltreVlan : « vlan: N » garde les ports de ce VLAN ; les VLAN lus
// deviennent des options « id · nom ».
func TestFiltreVlan(t *testing.T) {
	for _, f := range []string{"vlan: 30", "vlan:30", "VLAN: 30 "} {
		if n := noms(OptionsInterfaces(interfacesLues, f)); !slices.Equal(n, []string{"Gi1/0/1", "Gi1/0/2"}) {
			t.Errorf("%q : %v", f, n)
		}
	}
	if n := noms(OptionsInterfaces(interfacesLues, "vlan: 30, actifs, poe")); !slices.Equal(n, []string{"Gi1/0/1"}) {
		t.Errorf("cumul : %v", n)
	}
	o := OptionsVLANs([]VLAN{{ID: 10, Nom: "Données"}, {ID: 30, Nom: "Caméras"}, {ID: 99}})
	if len(o) != 3 || o[1] != (Option{Valeur: "30", Libelle: "30 · Caméras"}) || o[2].Libelle != "99" {
		t.Errorf("VLAN : %+v", o)
	}
}

// TestDepuisLignes : les lignes @interface et @vlan d'un inventaire
// donnent la lecture ; les autres lignes et les VLAN illisibles sont
// ignorés.
func TestDepuisLignes(t *testing.T) {
	var l []lignes.Ligne
	for _, s := range []string{
		`@equipement serie=FOC1`,
		`@interface nom=Gi1/0/1 etat=connected mode=access vlan=30 poe=on description="Caméra hall"`,
		`@vlan id=30 nom=Caméras`,
		`@vlan id=30 nom=Doublon`,
	} {
		x, ok := lignes.Analyser(s)
		if !ok {
			t.Fatalf("ligne %q", s)
		}
		l = append(l, x)
	}
	// Une ligne d'un boîtier hostile, non revalidée.
	l = append(l, lignes.Ligne{Type: lignes.TypeVLAN, Champs: map[string]string{"id": "pas-un-vlan"}})
	is, vs := DepuisLignes(l)
	if len(is) != 1 || is[0] != interfacesLues[0] {
		t.Errorf("interfaces %+v", is)
	}
	if len(vs) != 1 || vs[0] != (VLAN{ID: 30, Nom: "Caméras"}) {
		t.Errorf("VLAN %+v", vs)
	}
}

// TestLectureAncienneRelire : un champ lu sur l'équipement propose
// « Relire » si la lecture manque ou date de plus de 15 min ; un champ
// source: script garde son propre mécanisme.
func TestLectureAncienneRelire(t *testing.T) {
	m := lire(t, `parametres:
  - id: ports
    type: choix
    source: interfaces
    filtre: poe
    multiple: true
  - id: vlan
    type: vlan
    source: vlans
  - id: autre
    type: choix
    source: script
`)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	c := Contexte{Maintenant: now, Lectures: map[string]time.Time{"ports": now.Add(-20 * time.Minute), "vlan": now.Add(-5 * time.Minute)}}
	champs := Construire(m, c)
	if p := champ(t, champs, "ports"); !p.Relire || !p.LuLe.Equal(now.Add(-20*time.Minute)) {
		t.Errorf("lecture de 20 min : %+v", p)
	}
	if v := champ(t, champs, "vlan"); v.Relire || v.LuLe.IsZero() {
		t.Errorf("lecture de 5 min : %+v", v)
	}
	if a := champ(t, champs, "autre"); a.Relire {
		t.Errorf("source script : %+v", a)
	}
	champs = Construire(m, Contexte{Maintenant: now})
	if p := champ(t, champs, "ports"); !p.Relire || !p.LuLe.IsZero() {
		t.Errorf("jamais lue : %+v", p)
	}
	if !ARelire(time.Time{}, now) || ARelire(now.Add(-FraicheurLecture+time.Second), now) || !ARelire(now.Add(-FraicheurLecture), now) {
		t.Error("ARelire")
	}
}

// TestConnexionDAbord : un formulaire qui lit des listes sur l'équipement
// demande la connexion en premier (les listes en dépendent) ; la
// connexion choisie est la demandée, sinon la seule proposée.
func TestConnexionDAbord(t *testing.T) {
	m := lire(t, "besoin: [equipement]\nparametres:\n  - id: ports\n    type: choix\n    source: interfaces\n  - id: note\n    type: texte\n")
	if !LuesSurEquipement(m) {
		t.Fatal("LuesSurEquipement")
	}
	champs := Construire(m, Contexte{Ports: []Option{{Valeur: "console1", Libelle: "console1"}}})
	if champs[0].ID != ChampConnexion || champs[1].ID != "ports" || champs[2].ID != "note" {
		t.Fatalf("ordre %+v", champs)
	}
	if cx := ConnexionChoisie(champs, ""); cx != "console:console1" {
		t.Errorf("seule connexion : %q", cx)
	}
	if cx := ConnexionChoisie(champs, " ssh:192.0.2.2 "); cx != "ssh:192.0.2.2" {
		t.Errorf("demandée : %q", cx)
	}
	deux := Construire(m, Contexte{Ports: []Option{{Valeur: "console1"}, {Valeur: "console2"}}})
	if cx := ConnexionChoisie(deux, ""); cx != "" {
		t.Errorf("deux connexions : %q", cx)
	}
	// Sans liste lue sur l'équipement : ordre du manifeste.
	m = lire(t, "besoin: [equipement]\nparametres:\n  - id: note\n    type: texte\n")
	if LuesSurEquipement(m) || Construire(m, Contexte{})[0].ID != "note" {
		t.Error("connexion déplacée sans liste lue")
	}
}

// TestSaisieLibreTechnicienSeul : hors mode technicien, seule une valeur
// lue sur l'équipement passe ; en mode technicien, une saisie libre passe
// si elle est valide pour la source (nom d'interface, numéro de VLAN).
func TestSaisieLibreTechnicienSeul(t *testing.T) {
	m := lire(t, `parametres:
  - id: ports
    type: choix
    source: interfaces
    multiple: true
  - id: vlan
    type: choix
    source: vlans
`)
	listes := map[string][]Option{"ports": {{Valeur: "Gi1/0/1", Libelle: "Gi1/0/1"}}, "vlan": {{Valeur: "30", Libelle: "30"}}}
	client := Construire(m, Contexte{Listes: listes})
	if v, errs := Valider(client, map[string][]string{"ports": {"Gi1/0/1"}, "vlan": {"30"}}); len(errs) != 0 || v["ports"] != "Gi1/0/1" {
		t.Fatalf("valeurs lues : %v %v", v, errs)
	}
	for _, c := range []map[string][]string{
		{"ports": {"Gi1/0/9"}},
		{"vlan": {"40"}},
	} {
		if _, errs := Valider(client, c); errs["ports"] != ErreurChoix && errs["vlan"] != ErreurChoix {
			t.Errorf("saisie libre hors mode technicien %v : %v", c, errs)
		}
	}
	if p := champ(t, client, "ports"); p.Libre {
		t.Error("champ libre hors mode technicien")
	}
	tech := Construire(m, Contexte{Listes: listes, ModeTechnicien: true})
	if v, errs := Valider(tech, map[string][]string{"ports": {"Gi1/0/9"}, "vlan": {"40"}}); len(errs) != 0 || v["ports"] != "Gi1/0/9" || v["vlan"] != "40" {
		t.Errorf("saisie libre en technicien : %v %v", v, errs)
	}
	if _, errs := Valider(tech, map[string][]string{"ports": {"Gi1/0/1; reload"}}); errs["ports"] != ErreurInterface {
		t.Errorf("interface invalide : %v", errs)
	}
	if _, errs := Valider(tech, map[string][]string{"vlan": {"5000"}}); errs["vlan"] != ErreurVLAN {
		t.Errorf("VLAN invalide : %v", errs)
	}
	// Rien de lu, hors mode technicien : le formulaire ne lance rien.
	vide := Construire(m, Contexte{})
	if _, errs := Valider(vide, map[string][]string{"ports": {"Gi1/0/1"}}); errs["ports"] != ErreurListeVide {
		t.Errorf("liste vide : %v", errs)
	}
}
