package formulaire

import "testing"

func TestLireCondition(t *testing.T) {
	cas := map[string]*Condition{
		"":                 nil,
		"redemarrer":       {Champ: "redemarrer", Operateur: "=="},
		"mode == trunk":    {Champ: "mode", Operateur: "==", Valeur: "trunk"},
		"mode!=acces":      {Champ: "mode", Operateur: "!=", Valeur: "acces"},
		" mode ==  'a b' ": {Champ: "mode", Operateur: "==", Valeur: "a b"},
		`mode == "trunk"`:  {Champ: "mode", Operateur: "==", Valeur: "trunk"},
	}
	for s, attendu := range cas {
		c := lireCondition(s)
		if (c == nil) != (attendu == nil) || (c != nil && *c != *attendu) {
			t.Errorf("lireCondition(%q) = %+v, %+v attendu", s, c, attendu)
		}
	}
}

func TestVisibleSi(t *testing.T) {
	m := lire(t, `parametres:
  - id: redemarrer
    type: case
  - id: delai
    type: nombre
    visible_si: redemarrer
  - id: mode
    type: choix
    options: [acces, trunk]
  - id: vlans
    type: vlan
    visible_si: mode == trunk
  - id: vlan
    type: vlan
    visible_si: mode != trunk
  - id: natif
    type: vlan
    visible_si: vlans
`)
	champs := Construire(m, Contexte{})
	if c := champ(t, champs, "vlans"); c.VisibleSi == nil || *c.VisibleSi != (Condition{"mode", "==", "trunk"}) {
		t.Fatalf("visible_si non lu : %+v", c)
	}
	cas := []struct {
		valeurs  map[string][]string
		visibles map[string]bool
	}{
		{map[string][]string{"mode": {"trunk"}}, map[string]bool{"delai": false, "vlans": true, "vlan": false}},
		{map[string][]string{"mode": {"acces"}, "redemarrer": {"on"}}, map[string]bool{"delai": true, "vlans": false, "vlan": true}},
		{map[string][]string{"redemarrer": {"false"}}, map[string]bool{"delai": false, "vlan": true}},
		// natif depends on vlans, itself hidden: hidden too.
		{map[string][]string{"mode": {"acces"}, "vlans": {"10"}}, map[string]bool{"natif": false}},
		{map[string][]string{"mode": {"trunk"}, "vlans": {"10"}}, map[string]bool{"natif": true}},
	}
	for i, c := range cas {
		vis := Visibles(champs, c.valeurs)
		for id, attendu := range c.visibles {
			if vis[id] != attendu {
				t.Errorf("cas %d : %s visible = %v, %v attendu", i, id, vis[id], attendu)
			}
		}
	}
}

// TestChampMasqueNonTransmis: a hidden field is neither validated nor
// passed on, even required and even filled in wrongly.
func TestChampMasqueNonTransmis(t *testing.T) {
	m := lire(t, `parametres:
  - id: mode
    type: choix
    options: [acces, trunk]
  - id: vlans
    type: vlan
    requis: true
    visible_si: mode == trunk
  - id: secret
    type: mot_de_passe
    visible_si: mode == trunk
`)
	champs := Construire(m, Contexte{})
	v, errs := Valider(champs, map[string][]string{"mode": {"acces"}, "vlans": {"9999"}, "secret": {"x"}})
	if len(errs) != 0 {
		t.Fatalf("champ masqué validé : %v", errs)
	}
	if _, ok := v["vlans"]; ok {
		t.Errorf("vlans masqué transmis : %v", v)
	}
	if _, ok := v["secret"]; ok {
		t.Errorf("secret masqué transmis : %v", v)
	}
	if _, errs := Valider(champs, map[string][]string{"mode": {"trunk"}}); errs["vlans"] != ErreurRequis {
		t.Errorf("visible et requis : %v", errs)
	}
}
