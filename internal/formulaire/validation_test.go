package formulaire

import "testing"

func f(x float64) *float64 { return &x }

func TestTypes(t *testing.T) {
	opts := []Option{{Valeur: "a"}, {Valeur: "b"}}
	cas := []struct {
		nom     string
		champ   Champ
		valeurs []string
		attendu string // valeur transmise si erreur == ""
		erreur  string
	}{
		{"texte", Champ{Type: "texte"}, []string{" sw1 "}, "sw1", ""},
		{"texte vide facultatif", Champ{Type: "texte"}, nil, "", ""},
		{"texte requis", Champ{Type: "texte", Requis: true}, []string{"  "}, "", ErreurRequis},
		{"texte défaut", Champ{Type: "texte", Defaut: "sw1"}, nil, "sw1", ""},
		{"texte motif", Champ{Type: "texte", Motif: "[a-z]+"}, []string{"abc"}, "abc", ""},
		{"texte motif entier", Champ{Type: "texte", Motif: "[a-z]+"}, []string{"abc1"}, "", ErreurMotif},
		{"texte motif faux", Champ{Type: "texte", Motif: "("}, []string{"abc"}, "", ErreurMotif},
		{"texte longueur", Champ{Type: "texte", Max: f(3)}, []string{"abcd"}, "", ErreurMax},
		{"texte une valeur", Champ{Type: "texte"}, []string{"a", "b"}, "", ErreurUneValeur},
		{"nombre", Champ{Type: "nombre", Min: f(1), Max: f(10)}, []string{"5"}, "5", ""},
		{"nombre texte", Champ{Type: "nombre"}, []string{"cinq"}, "", ErreurNombre},
		{"nombre min", Champ{Type: "nombre", Min: f(1)}, []string{"0"}, "", ErreurMin},
		{"nombre max", Champ{Type: "nombre", Max: f(10)}, []string{"11"}, "", ErreurMax},
		{"nombre défaut", Champ{Type: "nombre", Defaut: 3}, nil, "3", ""},
		{"choix", Champ{Type: "choix", Options: opts}, []string{"b"}, "b", ""},
		{"choix hors liste", Champ{Type: "choix", Options: opts}, []string{"c"}, "", ErreurChoix},
		{"choix multiple", Champ{Type: "choix", Options: opts, Multiple: true}, []string{"a", "b"}, "a b", ""},
		{"choix multiple hors liste", Champ{Type: "choix", Options: opts, Multiple: true}, []string{"a", "z"}, "", ErreurChoix},
		{"case cochée", Champ{Type: "case"}, []string{"on"}, "true", ""},
		{"case décochée", Champ{Type: "case"}, nil, "false", ""},
		{"case false", Champ{Type: "case"}, []string{"false"}, "false", ""},
		{"case faux", Champ{Type: "case"}, []string{"peut-être"}, "", ErreurCase},
		{"ip v4", Champ{Type: "ip"}, []string{"192.0.2.1"}, "192.0.2.1", ""},
		{"ip v6", Champ{Type: "ip"}, []string{"2001:db8::1"}, "2001:db8::1", ""},
		{"ip fausse", Champ{Type: "ip"}, []string{"192.0.2.300"}, "", ErreurIP},
		{"ip zone", Champ{Type: "ip"}, []string{"fe80::1%eth0"}, "", ErreurIP},
		{"réseau", Champ{Type: "reseau"}, []string{"192.0.2.0/24"}, "192.0.2.0/24", ""},
		{"réseau sans masque", Champ{Type: "reseau"}, []string{"192.0.2.0"}, "", ErreurReseau},
		{"réseau hôte", Champ{Type: "reseau"}, []string{"192.0.2.1/24"}, "", ErreurReseau},
		{"vlan", Champ{Type: "vlan"}, []string{"30"}, "30", ""},
		{"vlan 0", Champ{Type: "vlan"}, []string{"0"}, "", ErreurVLAN},
		{"vlan 4095", Champ{Type: "vlan"}, []string{"4095"}, "", ErreurVLAN},
		{"vlan 4094", Champ{Type: "vlan"}, []string{"4094"}, "4094", ""},
		{"vlan texte", Champ{Type: "vlan"}, []string{"dix"}, "", ErreurVLAN},
		{"vlan multiple", Champ{Type: "vlan", Multiple: true}, []string{"10", "20"}, "10 20", ""},
		{"interface", Champ{Type: "interface"}, []string{"GigabitEthernet1/0/1"}, "GigabitEthernet1/0/1", ""},
		{"interface sous-interface", Champ{Type: "interface"}, []string{"Gi0/0.10"}, "Gi0/0.10", ""},
		{"interface espace", Champ{Type: "interface"}, []string{"Gi 0/1"}, "", ErreurInterface},
		{"interface chiffre d'abord", Champ{Type: "interface"}, []string{"0/1"}, "", ErreurInterface},
		{"interface injection", Champ{Type: "interface"}, []string{"Gi0/1;reload"}, "", ErreurInterface},
		{"mot de passe", Champ{Type: "mot_de_passe"}, []string{" a b "}, " a b ", ""},
		{"mot de passe requis", Champ{Type: "mot_de_passe", Requis: true}, nil, "", ErreurRequis},
		// Seul, sans connexion : coffre réservé à CoffrePartout (TestCoffreSansConnexion).
		{"identifiant", Champ{Type: "identifiant", Options: []Option{{Valeur: "7"}}, CoffrePartout: true}, []string{"7"}, "7", ""},
		{"identifiant autre", Champ{Type: "identifiant", Options: []Option{{Valeur: "7"}}, CoffrePartout: true}, []string{"8"}, "", ErreurChoix},
		{"fichier", Champ{Type: "fichier", Options: []Option{{Valeur: "12"}}}, []string{"12"}, "12", ""},
		{"fichier autre", Champ{Type: "fichier", Options: []Option{{Valeur: "12"}}}, []string{"13"}, "", ErreurChoix},
		{"port", Champ{Type: "port_console", Options: []Option{{Valeur: "console1"}, {Valeur: "console2"}}}, []string{"console2"}, "console2", ""},
		{"port autre", Champ{Type: "port_console", Options: []Option{{Valeur: "console1"}, {Valeur: "console2"}}}, []string{"console3"}, "", ErreurChoix},
		{"type inconnu", Champ{Type: "date"}, []string{"x"}, "", ErreurType},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			c.champ.ID = "x"
			valeurs := map[string][]string{}
			if c.valeurs != nil {
				valeurs["x"] = c.valeurs
			}
			v, errs := Valider([]Champ{c.champ}, valeurs)
			if errs["x"] != c.erreur {
				t.Fatalf("erreur %q, %q attendue", errs["x"], c.erreur)
			}
			if c.erreur == "" && v["x"] != c.attendu {
				t.Errorf("valeur %q, %q attendue", v["x"], c.attendu)
			}
		})
	}
}

func TestMotDePasseJamaisRenvoye(t *testing.T) {
	m := lire(t, `parametres:
  - id: nom
    type: texte
    requis: true
  - id: secret
    type: mot_de_passe
    defaut: hunter2
`)
	champs := Construire(m, Contexte{})
	if c := champ(t, champs, "secret"); c.Defaut != nil {
		t.Errorf("défaut d'un mot de passe rendu : %+v", c)
	}
	postees := map[string][]string{"secret": {"hunter2"}}
	_, errs := Valider(champs, postees)
	if errs["nom"] == "" {
		t.Fatal("formulaire incomplet accepté")
	}
	re := AReafficher(champs, postees)
	if _, ok := re["secret"]; ok {
		t.Errorf("mot de passe réaffiché : %v", re)
	}
	postees["nom"] = []string{"sw1"}
	if re := AReafficher(champs, postees); re["nom"][0] != "sw1" {
		t.Errorf("autres valeurs perdues : %v", re)
	}
	if _, ok := postees["secret"]; !ok {
		t.Error("AReafficher modifie les valeurs postées")
	}
}

// TestFormulaireInvalideNeLanceRien : à la moindre erreur, aucune valeur
// n'est rendue : rien à lancer.
func TestFormulaireInvalideNeLanceRien(t *testing.T) {
	m := lire(t, `besoin: [equipement]
parametres:
  - id: vlan
    type: vlan
  - id: nom
    type: texte
`)
	champs := Construire(m, Contexte{Connexions: []Option{{Valeur: "ssh:192.0.2.1"}, {Valeur: "ssh:192.0.2.2"}}})
	v, errs := Valider(champs, map[string][]string{"vlan": {"5000"}, "nom": {"sw1"}, ChampConnexion: {"ssh:192.0.2.1"}})
	if v != nil || errs["vlan"] != ErreurVLAN {
		t.Fatalf("formulaire invalide : %v, %v", v, errs)
	}
	v, errs = Valider(champs, map[string][]string{"vlan": {"10"}, "nom": {"sw1"}})
	if v != nil || errs[ChampConnexion] != ErreurRequis {
		t.Fatalf("connexion manquante : %v, %v", v, errs)
	}
	v, errs = Valider(champs, map[string][]string{"vlan": {"10"}, "nom": {"sw1"}, ChampConnexion: {"ssh:192.0.2.1"}})
	if len(errs) != 0 || len(v) != 3 {
		t.Fatalf("formulaire valide : %v, %v", v, errs)
	}
	// Une valeur postée hors du formulaire n'est jamais transmise.
	v, _ = Valider(champs, map[string][]string{"vlan": {"10"}, ChampConnexion: {"ssh:192.0.2.1"}, "intrus": {"x"}})
	if _, ok := v["intrus"]; ok {
		t.Errorf("valeur hors formulaire transmise : %v", v)
	}
}
