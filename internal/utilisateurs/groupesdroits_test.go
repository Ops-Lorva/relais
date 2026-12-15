package utilisateurs

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
)

func droitsDe(t *testing.T, d *app.Deps, id int64) app.Droits {
	t.Helper()
	var x app.Droits
	if err := d.DB.QueryRow(`SELECT droits FROM utilisateur_droits WHERE utilisateur_id = ?`, id).Scan(&x); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestGroupesLivres(t *testing.T) {
	d, _ := hub(t)
	admin, _ := compte(t, d, "Ada", "admin")
	tech, _ := compte(t, d, "Tom", "technicien")
	if g := entier(t, d, `SELECT groupe_droits_id FROM utilisateurs WHERE id = ?`, admin); g != droits.GroupeAdministrateur {
		t.Fatalf("groupe de l'admin : %d", g)
	}
	if g := entier(t, d, `SELECT groupe_droits_id FROM utilisateurs WHERE id = ?`, tech); g != droits.GroupeTechnicien {
		t.Fatalf("groupe du technicien : %d", g)
	}
	// The shipped Technicien group: the field rights, except the API keys,
	// which are granted separately.
	x := droitsDe(t, d, tech)
	for c := range droits.Technicien() {
		if !x[c] {
			t.Errorf("le groupe Technicien livré n'a pas %s", c)
		}
	}
	// Retired codes (web.libre, ssh.libre) stay in the database, ignored.
	for c := range x {
		if !droits.Connu(c) {
			delete(x, c)
		}
	}
	if len(x) != len(droits.Technicien()) || x[droits.APICles] {
		t.Errorf("droits du technicien : %v", x)
	}
	// The role and the group follow each other, both ways.
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET role = 'admin' WHERE id = ?`, tech); err != nil {
		t.Fatal(err)
	}
	if g := entier(t, d, `SELECT groupe_droits_id FROM utilisateurs WHERE id = ?`, tech); g != droits.GroupeAdministrateur {
		t.Errorf("rôle admin : groupe %d", g)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET groupe_droits_id = 2 WHERE id = ?`, tech); err != nil {
		t.Fatal(err)
	}
	var role string
	d.DB.QueryRow(`SELECT role FROM utilisateurs WHERE id = ?`, tech).Scan(&role)
	if role != "technicien" {
		t.Errorf("groupe Technicien : rôle %q", role)
	}
}

func TestPeut(t *testing.T) {
	admin := &app.Utilisateur{Role: "admin"}
	tous := &app.Utilisateur{Role: "technicien", TousSites: true, Droits: app.Droits{droits.JournalVoir: true, droits.ConsoleOuvrir: true}}
	limite := &app.Utilisateur{Role: "technicien", Droits: app.Droits{droits.JournalVoir: true, droits.ConsoleOuvrir: true}}
	var personne *app.Utilisateur
	for _, c := range []struct {
		nom   string
		u     *app.Utilisateur
		droit string
		veut  bool
	}{
		{"admin, tout", admin, droits.ReglagesGerer, true},
		{"droit accordé", tous, droits.JournalVoir, true},
		{"droit absent", tous, droits.ReglagesGerer, false},
		{"terrain, compte limité", limite, droits.ConsoleOuvrir, true},
		{"gestion, compte limité", limite, droits.JournalVoir, false},
		{"personne", personne, droits.ConsoleOuvrir, false},
	} {
		if got := c.u.Peut(c.droit); got != c.veut {
			t.Errorf("%s : Peut(%s) = %v", c.nom, c.droit, got)
		}
	}
}

func TestGroupeDeDroits(t *testing.T) {
	d, h := hub(t)
	ctx := context.Background()
	adminID, admin := compte(t, d, "Ada", "admin")
	chefID, chef := compte(t, d, "Chef", "technicien")
	_, tom := compte(t, d, "Tom", "technicien")
	u := &app.Utilisateur{ID: adminID, Nom: "Ada", Role: "admin"}

	if w := requete(h, "GET", "/audit", nil, chef); w.Code != http.StatusForbidden {
		t.Fatalf("journal sans le droit : %d", w.Code)
	}
	gid, err := EcrireGroupeDroits(ctx, d, u, 0, " Chef d'équipe ", []string{droits.JournalVoir, droits.ConsoleOuvrir, "inconnu"})
	if err != nil {
		t.Fatal(err)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM groupe_droits_en_cours WHERE groupe_id = ?`, gid); n != 2 {
		t.Fatalf("droits écrits : %d (un code inconnu ne s'écrit pas)", n)
	}
	if _, err := EcrireGroupeDroits(ctx, d, u, 0, "chef d'équipe", nil); !errors.Is(err, errGroupeNomPris) {
		t.Errorf("nom en double : %v", err)
	}
	if _, err := EcrireGroupeDroits(ctx, d, u, droits.GroupeAdministrateur, "Autre", nil); !errors.Is(err, errGroupeSysteme) {
		t.Errorf("groupe Administrateur modifié : %v", err)
	}

	// The account's sheet sets the group.
	w := requete(h, "POST", "/users/"+strconv.FormatInt(chefID, 10), url.Values{"groupe": {strconv.FormatInt(gid, 10)}, "acces": {"tous"},
		"elevation": {eleve(t, d, admin)}}, admin)
	if g := entier(t, d, `SELECT groupe_droits_id FROM utilisateurs WHERE id = ?`, chefID); w.Code != http.StatusOK || g != gid {
		t.Fatalf("pose du groupe : %d, groupe %d", w.Code, g)
	}
	if w := requete(h, "GET", "/audit", nil, chef); w.Code != http.StatusOK {
		t.Errorf("journal avec le droit : %d", w.Code)
	}
	if w := requete(h, "GET", "/audit", nil, tom); w.Code != http.StatusForbidden {
		t.Errorf("journal, autre technicien : %d", w.Code)
	}
	if w := requete(h, "GET", "/settings/users", nil, chef); w.Code != http.StatusForbidden {
		t.Errorf("utilisateurs sans le droit : %d", w.Code)
	}
	// A management group requires all the sites.
	w = requete(h, "POST", "/users/"+strconv.FormatInt(chefID, 10), url.Values{"groupe": {strconv.FormatInt(gid, 10)}, "acces": {"certains"}}, admin)
	if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
		t.Errorf("groupe de gestion, sites choisis : %d", w.Code)
	}
	if entier(t, d, `SELECT tous_sites FROM utilisateurs WHERE id = ?`, chefID) != 1 {
		t.Error("le compte a perdu « tous les sites »")
	}

	// Right removed: the row stays, the account loses the right at the next request.
	if _, err := EcrireGroupeDroits(ctx, d, u, gid, "Chef d'équipe", []string{droits.ConsoleOuvrir}); err != nil {
		t.Fatal(err)
	}
	if w := requete(h, "GET", "/audit", nil, chef); w.Code != http.StatusForbidden {
		t.Errorf("journal après retrait du droit : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = ? AND droit = ? AND retire_le IS NOT NULL`, gid, droits.JournalVoir); n != 1 {
		t.Errorf("ligne du droit retiré : %d", n)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action LIKE 'journal.rights_group_%'`); n != 2 {
		t.Errorf("écritures au journal : %d", n)
	}

	// Screens, and write refused without elevation.
	for _, p := range []string{"/settings/rights", "/settings/rights/new", "/settings/rights/1", "/settings/rights/" + strconv.FormatInt(gid, 10)} {
		if w := requete(h, "GET", p, nil, admin); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "rights.") {
			t.Errorf("GET %s : %d", p, w.Code)
		}
		if w := requete(h, "GET", p, nil, tom); w.Code != http.StatusForbidden {
			t.Errorf("GET %s par un technicien : %d", p, w.Code)
		}
	}
	w = requete(h, "POST", "/settings/rights", url.Values{"nom": {"Sans élévation"}}, admin)
	if w.Code == http.StatusSeeOther && w.Header().Get("Location") == "/settings/rights" {
		t.Error("groupe créé sans élévation")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM groupes_droits WHERE nom = 'Sans élévation'`); n != 0 {
		t.Error("groupe écrit sans élévation")
	}
}

// TestRetiredRights: web.libre and ssh.libre, retired from the catalog,
// stay in the database (the shipped Technician group has them since
// migration 850): the screens show neither, the count ignores them, and
// saving the group leaves their rows as they are.
func TestRetiredRights(t *testing.T) {
	d, h := hub(t)
	ctx := context.Background()
	adminID, admin := compte(t, d, "Ada", "admin")
	u := &app.Utilisateur{ID: adminID, Nom: "Ada", Role: "admin"}
	for _, c := range []string{"web.libre", "ssh.libre"} {
		if droits.Connu(c) {
			t.Errorf("%s still in the catalog", c)
		}
		if n := entier(t, d, `SELECT COUNT(*) FROM groupe_droits_en_cours WHERE groupe_id = 2 AND droit = ?`, c); n != 1 {
			t.Fatalf("%s: %d rows", c, n)
		}
	}
	for _, p := range []string{"/settings/rights", "/settings/rights/2"} {
		w := requete(h, "GET", p, nil, admin)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "web.libre") || strings.Contains(w.Body.String(), "ssh.libre") {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	g, ok, err := lireGroupe(ctx, d.DB, droits.GroupeTechnicien)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n := g.NbDroits(); n != len(droits.Technicien()) {
		t.Errorf("NbDroits %d, want %d", n, len(droits.Technicien()))
	}
	var garder []string
	for c := range droits.Technicien() {
		garder = append(garder, c)
	}
	if _, err := EcrireGroupeDroits(ctx, d, u, droits.GroupeTechnicien, g.Nom, garder); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"web.libre", "ssh.libre"} {
		if n := entier(t, d, `SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 2 AND droit = ? AND retire_le IS NULL`, c); n != 1 {
			t.Errorf("%s after saving: %d rows", c, n)
		}
	}
}

// TestShippedGroupNamesTranslated: a shipped group whose name was never
// changed reads in the interface's language, whatever language the hub
// was installed in; a renamed group keeps its name.
func TestShippedGroupNamesTranslated(t *testing.T) {
	d, h := hub(t)
	adminID, admin := compte(t, d, "Ada", "admin")
	tom, _ := compte(t, d, "Tom", "technicien")
	pages := []string{"/settings/rights", "/settings/users", "/settings/users/new", "/settings/users/" + strconv.FormatInt(tom, 10), "/settings/rights/2"}
	for _, c := range []struct{ langue, admin, tech string }{
		{"en", "Administrator", "Technician"},
		{"es", "Administrador", "Técnico"},
		{"fr", "Administrateur", "Technicien"},
	} {
		if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = ? WHERE id = ?`, c.langue, adminID); err != nil {
			t.Fatal(err)
		}
		// Hubs installed in French or in English: the same display.
		for _, installe := range [][2]string{{"Administrateur", "Technicien"}, {"Administrator", "Technician"}} {
			if _, err := d.DB.Exec(`UPDATE groupes_droits SET nom = CASE id WHEN 1 THEN ? ELSE ? END WHERE id IN (1, 2)`, installe[0], installe[1]); err != nil {
				t.Fatal(err)
			}
			for _, p := range pages {
				corps := requete(h, "GET", p, nil, admin).Body.String()
				if !strings.Contains(corps, c.tech) {
					t.Errorf("%s, installé %q, %s : %q absent", c.langue, installe[1], p, c.tech)
				}
				if p == "/settings/rights" && !strings.Contains(corps, ">"+c.admin+"<") {
					t.Errorf("%s, installé %q, %s : %q absent", c.langue, installe[0], p, c.admin)
				}
			}
		}
	}
	if _, err := d.DB.Exec(`UPDATE groupes_droits SET nom = 'Terrain' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en' WHERE id = ?`, adminID); err != nil {
		t.Fatal(err)
	}
	if corps := requete(h, "GET", "/settings/rights", nil, admin).Body.String(); !strings.Contains(corps, ">Terrain<") || strings.Contains(corps, "Technician") {
		t.Error("un groupe renommé ne garde pas son nom")
	}
}

// TestShippedGroupNameTaken: a shipped group still under its shipped name
// holds that name in every language; renamed, it frees them.
func TestShippedGroupNameTaken(t *testing.T) {
	d, _ := hub(t)
	ctx := context.Background()
	adminID, _ := compte(t, d, "Ada", "admin")
	u := &app.Utilisateur{ID: adminID, Nom: "Ada", Role: "admin"}
	for _, nom := range []string{"Technician", "técnico", "Administrator"} {
		if _, err := EcrireGroupeDroits(ctx, d, u, 0, nom, nil); !errors.Is(err, errGroupeNomPris) {
			t.Errorf("%q : %v", nom, err)
		}
	}
	if _, err := EcrireGroupeDroits(ctx, d, u, droits.GroupeTechnicien, "Technician", nil); err != nil {
		t.Errorf("le groupe Technicien reprend un de ses noms : %v", err)
	}
	if _, err := EcrireGroupeDroits(ctx, d, u, droits.GroupeTechnicien, "Terrain", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := EcrireGroupeDroits(ctx, d, u, 0, "Technician", nil); err != nil {
		t.Errorf("nom libéré par le renommage : %v", err)
	}
}
