package formulaire

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// manifesteEquipement : script besoin equipement avec un identifiant
// requis (recuperer-config du PoC de la red team J5).
func manifesteEquipement(t *testing.T) manifeste.Manifeste {
	t.Helper()
	m, err := manifeste.Lire([]byte("nom: recuperer-config\ndescription: x\nversion: 1.0.0\npublic: technicien\nbesoin: [equipement]\nduree_max: 5m\nexecutable: run.sh\nparametres:\n  - id: acces\n    type: identifiant\n    libelle: Acces\n    requis: true\netapes: [a]\n"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestCoffreVersConnexionDeclaree (red team J5, élevé) : hors admin, un
// identifiant du coffre ne part que vers une connexion déclarée du
// boîtier (ports, équipements) ; vers une adresse saisie ou seulement
// proposée (scan, récentes), il est refusé. L'admin garde le coffre
// partout.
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
		{"telnet:127.0.0.1", false, true}, // PoC : adresse de l'attaquant
		{"192.0.2.50", false, true},
		{"telnet:192.0.2.9", false, true}, // hôte du scan, proposé mais non déclaré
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

// TestIdentifiantManuel : avec une connexion libre, l'identifiant peut se
// saisir à la main (Manuel).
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
