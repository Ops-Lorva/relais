package utilisateurs

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestPromotionAdmin: setting or changing an account's role or rights
// group needs elevation; only an admin gives the Administrator group,
// to another account or to itself. Changing sites alone does not need
// elevation.
func TestPromotionAdmin(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	gaston, cGaston := compte(t, d, "Gaston", "technicien")
	for _, q := range []string{
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (10, 'Gestion', 1)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (10, 'utilisateurs.gerer', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET groupe_droits_id = 10 WHERE id = ?`, gaston); err != nil {
		t.Fatal(err)
	}
	admins := func() int64 { return entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE role = 'admin'`) }
	comptes := func() int64 { return entier(t, d, `SELECT COUNT(*) FROM utilisateurs`) }
	g := itoa(droits.GroupeAdministrateur)

	// The manager who is not admin: refused, even elevated.
	jg := eleve(t, d, cGaston)
	for _, c := range []struct {
		chemin string
		form   url.Values
	}{
		{"/users/" + itoa(lea), url.Values{"groupe": {g}, "acces": {"tous"}}},
		{"/users/" + itoa(lea), url.Values{"role": {"admin"}, "acces": {"tous"}}},
		{"/users/" + itoa(gaston), url.Values{"groupe": {g}, "acces": {"tous"}}},
		{"/users", url.Values{"nom": {"Max"}, "email": {"max@exemple.fr"}, "groupe": {g}, "acces": {"tous"}}},
	} {
		c.form.Set("elevation", jg)
		if w := requete(h, "POST", c.chemin, c.form, cGaston); w.Code != http.StatusForbidden {
			t.Errorf("Gaston, %s %v : %d", c.chemin, c.form, w.Code)
		}
	}
	if admins() != 1 || comptes() != 3 {
		t.Fatalf("admins %d, comptes %d", admins(), comptes())
	}
	// The Administrator group is not offered to him.
	if c := requete(h, "GET", "/settings/users/new", nil, cGaston).Body.String(); strings.Contains(c, `<option value="`+g+`"`) {
		t.Error("groupe Administrateur proposé à Gaston")
	}
	if c := requete(h, "GET", "/settings/users/new", nil, admin).Body.String(); !strings.Contains(c, `<option value="`+g+`"`) {
		t.Error("groupe Administrateur absent pour l'admin")
	}
	// He still creates and manages technicians, elevated.
	if w := requete(h, "POST", "/users", url.Values{"nom": {"Max"}, "email": {"max@exemple.fr"}, "groupe": {itoa(droits.GroupeTechnicien)},
		"acces": {"tous"}, "elevation": {jg}}, cGaston); w.Code != http.StatusOK {
		t.Fatalf("Gaston crée un technicien : %d", w.Code)
	}

	// The admin: elevation required to set a role or a group.
	if w := requete(h, "POST", "/users", url.Values{"nom": {"Zoé"}, "email": {"zoe@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}}, admin); w.Code != http.StatusForbidden {
		t.Fatalf("création sans élévation : %d", w.Code)
	}
	if n := comptes(); n != 4 {
		t.Fatalf("%d comptes", n)
	}
	droitsPublies := evenementsRecus(d, evenements.UtilisateurDroits)
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"groupe": {g}, "acces": {"tous"}}, admin); w.Code != http.StatusForbidden {
		t.Fatalf("promotion sans élévation : %d", w.Code)
	}
	if admins() != 1 {
		t.Fatal("promue sans élévation")
	}
	// Sites alone: no elevation.
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"1"}}, admin); w.Code != http.StatusOK {
		t.Fatalf("sites sans élévation : %d", w.Code)
	}
	recu(t, droitsPublies)
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"groupe": {g}, "acces": {"tous"}, "elevation": {eleve(t, d, admin)}}, admin); w.Code != http.StatusOK {
		t.Fatalf("promotion : %d", w.Code)
	}
	if admins() != 2 {
		t.Fatal("non promue")
	}
	if e := recu(t, droitsPublies); e.SujetID == nil || *e.SujetID != lea {
		t.Fatalf("événement %+v", e)
	}

	// utilisateur.droits is notified to the admins, checked by default.
	def, ok := evenements.Definir(evenements.UtilisateurDroits)
	if !ok || def.Audience != evenements.AudienceAdmin || !def.ParDefaut || def.Obligatoire {
		t.Fatalf("catalogue : %+v %v", def, ok)
	}
}
