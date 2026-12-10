package formulaire

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// manifesteEquipement: script with need equipement and a required
// credential (recuperer-config of the red team J5 PoC).
func manifesteEquipement(t *testing.T) manifeste.Manifeste {
	t.Helper()
	m, err := manifeste.Lire([]byte("nom: recuperer-config\ndescription: x\nversion: 1.0.0\npublic: technicien\nbesoin: [equipement]\nduree_max: 5m\nexecutable: run.sh\nparametres:\n  - id: acces\n    type: identifiant\n    libelle: Acces\n    requis: true\netapes: [a]\n"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestCoffreVersConnexionDeclaree (red team J5, high): except for the
// admin, a vault credential only goes to a declared connection of the box
// (ports, devices); to an entered or merely offered address (scan,
// recent), it is refused. The admin keeps the vault everywhere.
func TestCoffreVersConnexionDeclaree(t *testing.T) {
	m := manifesteEquipement(t)
	c := Contexte{
		Identifiants: []Option{{Valeur: "7", Libelle: "admin global"}},
		Ports:        []Option{{Valeur: "console1"}},
		Connexions:   []Option{{Valeur: "ssh:192.0.2.2"}, {Valeur: "telnet:192.0.2.9"}},
		Declarees:    []string{"ssh:192.0.2.2"},
	}
	for _, cas := range []struct {
		connexion string
		admin     bool
		refus     bool
	}{
		{"telnet:127.0.0.1", false, true}, // PoC: the attacker's address
		{"192.0.2.50", false, true},
		{"telnet:192.0.2.9", false, true}, // scan host, offered but not declared
		{"ssh:192.0.2.2", false, false},
		{"console:console1", false, false},
		{"telnet:127.0.0.1", true, false},
	} {
		c.CoffrePartout = cas.admin
		ok, errs := Valider(Construire(m, c), map[string][]string{ChampConnexion: {cas.connexion}, "acces": {"7"}})
		if cas.refus && (errs["acces"] != ErreurCoffre || ok != nil) {
			t.Errorf("%s (admin %v) : erreurs %v, refus du coffre attendu", cas.connexion, cas.admin, errs)
		}
		if !cas.refus && len(errs) != 0 {
			t.Errorf("%s (admin %v) : erreurs %v", cas.connexion, cas.admin, errs)
		}
	}
}

// TestIdentifiantManuel: with a free connection, the credential can be
// entered by hand (Manuel).
func TestIdentifiantManuel(t *testing.T) {
	champs := Construire(manifesteEquipement(t), Contexte{Identifiants: []Option{{Valeur: "7"}}})
	if champs[0].ID != "acces" || !champs[0].Manuel {
		t.Errorf("identifiant sans saisie manuelle : %+v", champs[0])
	}
	m, _ := manifeste.Lire([]byte("nom: x\ndescription: x\nversion: 1.0.0\npublic: technicien\nbesoin: [console]\nexecutable: run.sh\nparametres:\n  - id: acces\n    type: identifiant\n"))
	if champs := Construire(m, Contexte{Identifiants: []Option{{Valeur: "7"}}}); champs[0].Manuel {
		t.Errorf("console seule : saisie manuelle proposée")
	}
}

// TestCoffreSansConnexion (red team J5): without a connection field (need
// aucun or reseau), the script chooses by itself where to send the
// credential; except for the admin, the vault is refused and the
// credential is entered by hand.
func TestCoffreSansConnexion(t *testing.T) {
	for _, besoin := range []string{"aucun", "reseau"} {
		m, err := manifeste.Lire([]byte("nom: x\ndescription: x\nversion: 1.0.0\npublic: technicien\nbesoin: [" + besoin + "]\nexecutable: run.sh\nparametres:\n  - id: acces\n    type: identifiant\n    requis: true\n"))
		if err != nil {
			t.Fatal(err)
		}
		c := Contexte{Identifiants: []Option{{Valeur: "7"}}}
		champs := Construire(m, c)
		if !champs[0].Manuel {
			t.Errorf("%s : identifiant sans saisie manuelle", besoin)
		}
		if ok, errs := Valider(champs, map[string][]string{"acces": {"7"}}); errs["acces"] != ErreurCoffre || ok != nil {
			t.Errorf("%s : erreurs %v, refus du coffre attendu", besoin, errs)
		}
		c.CoffrePartout = true
		if _, errs := Valider(Construire(m, c), map[string][]string{"acces": {"7"}}); len(errs) != 0 {
			t.Errorf("%s, admin : erreurs %v", besoin, errs)
		}
	}
}

// TestIdentifiantGlobalSansDefaut (red team J6): a SansDefaut option
// (global credential) is never the field's default; a field sent empty
// therefore does not take it. The next one that is not, does.
func TestIdentifiantGlobalSansDefaut(t *testing.T) {
	m := manifesteEquipement(t)
	c := Contexte{Identifiants: []Option{{Valeur: "7", Libelle: "admin global", SansDefaut: true}}, Ports: []Option{{Valeur: "console1"}}}
	ch := Construire(m, c)
	if ch[0].ID != "acces" || ch[0].Defaut != nil {
		t.Fatalf("global seul : défaut %v", ch[0].Defaut)
	}
	if ok, errs := Valider(ch, map[string][]string{ChampConnexion: {"console:console1"}}); ok != nil || errs["acces"] == "" {
		t.Errorf("envoyé sans choix : %v %v", ok, errs)
	}
	c.Identifiants = []Option{{Valeur: "7", SansDefaut: true}, {Valeur: "8"}}
	if ch := Construire(m, c); ch[0].Defaut != "8" {
		t.Errorf("défaut %v, 8 attendu", ch[0].Defaut)
	}
}
