package utilisateurs

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// gestionnaire makes Gaston a technician of group 10 "Gestion"
// (utilisateurs.gerer and console.ouvrir), all sites, and group 11
// "Réglages" (reglages.gerer) for nobody yet.
func gestionnaire(t *testing.T, d *app.Deps) (int64, *http.Cookie) {
	t.Helper()
	gaston, c := compte(t, d, "Gaston", "technicien")
	for _, q := range []string{
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (10, 'Gestion', 1), (11, 'Réglages', 1)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (10, 'utilisateurs.gerer', 1), (10, 'console.ouvrir', 1), (11, 'reglages.gerer', 1)`,
		`UPDATE utilisateurs SET groupe_droits_id = 10 WHERE nom = 'Gaston'`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return gaston, c
}

// TestGestionnaireNeTouchePasUnAdmin: a non-admin holder of
// utilisateurs.gerer changes nothing of an admin account: neither its
// sheet nor its state, invitation or second factor.
func TestGestionnaireNeTouchePasUnAdmin(t *testing.T) {
	d, h := hub(t)
	bruno, _ := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	_, c := gestionnaire(t, d)
	j := eleve(t, d, c)
	for _, x := range []struct {
		chemin string
		form   url.Values
	}{
		{"/users/" + itoa(bruno), url.Values{"nom": {"Brunot"}, "role": {"admin"}, "acces": {"tous"}}},
		{"/users/" + itoa(bruno), url.Values{"groupe": {itoa(droits.GroupeTechnicien)}, "acces": {"tous"}}},
		{"/users/" + itoa(bruno) + "/disable", url.Values{}},
		{"/users/" + itoa(bruno) + "/enable", url.Values{}},
		{"/users/" + itoa(bruno) + "/invite", url.Values{}},
		{"/users/" + itoa(bruno) + "/reset-2fa", url.Values{}},
	} {
		x.form.Set("elevation", j)
		if w := requete(h, "POST", x.chemin, x.form, c); w.Code != http.StatusForbidden {
			t.Errorf("%s %v : %d", x.chemin, x.form, w.Code)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND nom = 'Bruno' AND role = 'admin' AND actif = 1`, bruno); n != 1 {
		t.Fatal("compte admin modifié")
	}
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"nom": {"Léa B."}, "role": {"technicien"}, "groupe": {itoa(droits.GroupeTechnicien)},
		"acces": {"tous"}, "elevation": {j}}, c); w.Code != http.StatusOK {
		t.Fatalf("Gaston modifie Léa : %d", w.Code)
	}
}

// TestGestionnaireBorneParSesDroits: a non-admin creates or changes a
// rights group with the rights they hold, never more, and does not give
// themselves a group that holds more than they do.
func TestGestionnaireBorneParSesDroits(t *testing.T) {
	d, h := hub(t)
	lea, _ := compte(t, d, "Léa", "technicien")
	gaston, c := gestionnaire(t, d)
	j := eleve(t, d, c)
	groupes := func() int64 { return entier(t, d, `SELECT COUNT(*) FROM groupes_droits`) }
	avant := groupes()
	if w := requete(h, "POST", "/settings/rights", url.Values{"nom": {"Tout"}, "droits": {droits.UtilisateursGerer, droits.ReglagesGerer},
		"elevation": {j}}, c); w.Code != http.StatusForbidden {
		t.Errorf("groupe avec un droit non détenu : %d", w.Code)
	}
	if groupes() != avant {
		t.Fatal("groupe créé")
	}
	if w := requete(h, "POST", "/settings/rights/10", url.Values{"nom": {"Gestion"}, "droits": {droits.UtilisateursGerer, droits.ConsoleOuvrir, droits.ReglagesGerer},
		"elevation": {j}}, c); w.Code != http.StatusForbidden {
		t.Errorf("droit non détenu ajouté à son groupe : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 10 AND droit = 'reglages.gerer' AND retire_le IS NULL`); n != 0 {
		t.Fatal("droit ajouté")
	}
	if w := requete(h, "POST", "/users/"+itoa(gaston), url.Values{"role": {"technicien"}, "groupe": {"11"}, "acces": {"tous"}, "elevation": {j}}, c); w.Code != http.StatusForbidden {
		t.Errorf("Gaston se donne un groupe plus large : %d", w.Code)
	}
	if n := entier(t, d, `SELECT groupe_droits_id FROM utilisateurs WHERE id = ?`, gaston); n == 11 {
		t.Fatal("Gaston dans le groupe Réglages")
	}
	// Another account's group stays his to give (documented: the right
	// covers accounts).
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "groupe": {"11"}, "acces": {"tous"}, "elevation": {j}}, c); w.Code != http.StatusOK {
		t.Errorf("groupe donné à Léa : %d", w.Code)
	}
	if w := requete(h, "POST", "/settings/rights", url.Values{"nom": {"Console"}, "droits": {droits.ConsoleOuvrir}, "elevation": {j}}, c); w.Code != http.StatusSeeOther {
		t.Errorf("groupe de ses propres droits : %d", w.Code)
	}
}

// TestDroitsJournalisesSiChanges: journal.user_rights_changed is written
// when the role, the rights group or the sites change, not for a name.
func TestDroitsJournalisesSiChanges(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	lignes := func() int64 {
		return entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.user_rights_changed'`)
	}
	base := url.Values{"role": {"technicien"}, "groupe": {itoa(droits.GroupeTechnicien)}, "acces": {"tous"}}
	f := url.Values{"nom": {"Léa B."}}
	for k, v := range base {
		f[k] = v
	}
	avant := lignes()
	if w := requete(h, "POST", "/users/"+itoa(lea), f, admin); w.Code != http.StatusOK {
		t.Fatalf("nom : %d", w.Code)
	}
	if lignes() != avant {
		t.Fatal("droits journalisés pour un nom")
	}
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "groupe": {itoa(droits.GroupeTechnicien)}, "acces": {"certains"}, "sites": {"1"}}, admin); w.Code != http.StatusOK {
		t.Fatalf("sites : %d", w.Code)
	}
	if lignes() != avant+1 {
		t.Fatal("changement de sites non journalisé")
	}
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "groupe": {itoa(droits.GroupeTechnicien)}, "acces": {"certains"}, "sites": {"1"}}, admin); w.Code != http.StatusOK {
		t.Fatalf("sans changement : %d", w.Code)
	}
	if lignes() != avant+1 {
		t.Fatal("droits journalisés sans changement")
	}
}

// TestFicheGroupeInitial: the account sheet redisplayed after an input
// error with another group keeps, for elevation.js, the group in the
// database: the choice shown is not taken for the initial one.
func TestFicheGroupeInitial(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	if _, err := d.DB.Exec(`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (10, 'Gestion', 1)`); err != nil {
		t.Fatal(err)
	}
	w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"nom": {"Léa"}, "email": {"pas une adresse"}, "role": {"technicien"}, "groupe": {"10"}, "acces": {"tous"}}, admin)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("saisie refusée : %d", w.Code)
	}
	corps := w.Body.String()
	if !strings.Contains(corps, `name="groupe" data-initial="`+itoa(droits.GroupeTechnicien)+`"`) || !strings.Contains(corps, `<option value="10" selected>`) {
		t.Fatalf("fiche : groupe initial absent")
	}
	js, err := os.ReadFile("../statique/static/js/elevation.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "data-initial") {
		t.Error("elevation.js ne lit pas data-initial")
	}
}
