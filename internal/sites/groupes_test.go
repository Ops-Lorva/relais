package sites

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
)

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s : %v", q, err)
	}
	return n
}

// preparerGroupes adds to preparer's set site 3 (Agence Sud), group 1
// Région Est (site 2) granted to Marc (account 3).
func preparerGroupes(t *testing.T, d *app.Deps) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO sites (id, nom, cree_le) VALUES (3, 'Agence Sud', 0)`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(3, 'marc@example.test', 'Marc', 'technicien', 0, 'x', 0)`,
		`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (1, 'Région Est', 0)`,
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 2, 0)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (3, 1, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGroupesAdmin(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	for _, c := range []struct{ m, p string }{
		{"GET", "/sites/groups"}, {"GET", "/sites/groups/new"}, {"GET", "/sites/groups/1"},
		{"POST", "/sites/groups"}, {"POST", "/sites/groups/1"}, {"POST", "/sites/groups/1/retire"},
	} {
		var f url.Values
		if c.m == "POST" {
			f = url.Values{"nom": {"X"}}
		}
		if w := faire(t, mux, lea, c.m, c.p, f); w.Code != 403 {
			t.Errorf("technicien %s %s : code %d", c.m, c.p, w.Code)
		}
	}
	// List: tabs, group, number of sites, accounts.
	b := faire(t, mux, admin, "GET", "/sites/groups", nil).Body.String()
	for _, m := range []string{`href="/sites/groups/1"`, "Région Est", "Marc", `href="/sites/groups/new"`, `aria-current="page">Groupes`} {
		if !strings.Contains(b, m) {
			t.Errorf("liste : %q absent", m)
		}
	}
	// Creation: name and sites, journal.
	w := faire(t, mux, admin, "POST", "/sites/groups", url.Values{"nom": {"Client Nord"}, "sites.s": {"1", "3"}})
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/sites/groups/") {
		t.Fatalf("création : code %d, %q", w.Code, w.Header().Get("Location"))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours gs JOIN groupes_en_cours g ON g.id = gs.groupe_id WHERE g.nom = 'Client Nord'`); n != 2 {
		t.Errorf("%d sites dans le groupe créé", n)
	}
	// Sheet: name, sites in the selector, accounts.
	b = faire(t, mux, admin, "GET", "/sites/groups/1", nil).Body.String()
	for _, m := range []string{`value="Région Est"`, `name="sites.s" value="2"`, "Cabinet Est", "Marc", `data-pick="sites"`, `data-types="s"`,
		`action="/sites/groups/1/retire"`, "Supprimer le groupe", "<b>1</b> site couvert"} {
		if !strings.Contains(b, m) {
			t.Errorf("fiche : %q absent", m)
		}
	}
	if w := faire(t, mux, admin, "GET", "/sites/groups/99", nil); w.Code != 404 {
		t.Errorf("groupe inconnu : %d", w.Code)
	}
	if w := faire(t, mux, admin, "GET", "/sites/groups/abc", nil); w.Code != 404 {
		t.Errorf("groupe illisible : %d", w.Code)
	}
}

// TestGroupeSansJS: the selector's buttons display the sheet again
// without saving anything; Enregistrer applies name and sites.
func TestGroupeSansJS(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	w := faire(t, mux, admin, "POST", "/sites/groups/1", url.Values{"nom": {"Région Est bis"}, "sites.s": {"2"}, "sites.q": {"agence"}, "pk": {"sites:?"}})
	b := w.Body.String()
	if w.Code != 200 || !strings.Contains(b, `value="sites:+s3"`) || !strings.Contains(b, `value="Région Est bis"`) || strings.Contains(b, `value="sites:+s1"`) {
		t.Fatalf("recherche sans JS : %d\n%s", w.Code, b)
	}
	w = faire(t, mux, admin, "POST", "/sites/groups/1", url.Values{"nom": {"Région Est"}, "sites.s": {"2"}, "pk": {"sites:+s3"}})
	if b := w.Body.String(); !strings.Contains(b, `name="sites.s" value="3"`) || !strings.Contains(b, "<b>2</b> sites couverts") {
		t.Errorf("ajout sans JS :\n%s", b)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours WHERE groupe_id = 1`); n != 1 {
		t.Fatalf("action du sélecteur enregistrée : %d sites", n)
	}
	w = faire(t, mux, admin, "POST", "/sites/groups/1", url.Values{"nom": {"Région Est bis"}, "sites.s": {"3"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/groups/1" {
		t.Fatalf("enregistrer : %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours WHERE groupe_id = 1 AND site_id = 3`); n != 1 {
		t.Error("site 3 absent")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours WHERE groupe_id = 1 AND site_id = 2`); n != 0 {
		t.Error("site 2 resté")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM groupe_sites WHERE groupe_id = 1 AND site_id = 2 AND retire_le IS NOT NULL`); n != 1 {
		t.Error("ligne du site 2 supprimée au lieu d'être retirée")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM groupes_en_cours WHERE id = 1 AND nom = 'Région Est bis'`); n != 1 {
		t.Error("nom non changé")
	}
	// Empty name: displayed again with a message, nothing saved.
	w = faire(t, mux, admin, "POST", "/sites/groups/1", url.Values{"nom": {" "}, "sites.s": {"1"}})
	if w.Code != http.StatusBadRequest || compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours WHERE groupe_id = 1 AND site_id = 1`) != 0 {
		t.Errorf("nom vide : %d", w.Code)
	}
}

func TestArchiverGroupe(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	w := faire(t, mux, admin, "POST", "/sites/groups/1/retire", url.Values{})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/groups" {
		t.Fatalf("code %d, %q", w.Code, w.Header().Get("Location"))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM groupes_sites WHERE id = 1 AND retire_le IS NOT NULL`); n != 1 {
		t.Error("groupe non archivé (ou supprimé)")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.group_archived'`); n != 1 {
		t.Error("journal")
	}
	if w := faire(t, mux, admin, "GET", "/sites/groups/1", nil); w.Code != 404 {
		t.Errorf("groupe archivé : %d", w.Code)
	}
	if b := faire(t, mux, admin, "GET", "/sites/groups", nil).Body.String(); strings.Contains(b, "Région Est") {
		t.Error("groupe archivé listé")
	}
	if w := faire(t, mux, admin, "POST", "/sites/groups/1/retire", url.Values{}); w.Code != 404 {
		t.Errorf("second archivage : %d", w.Code)
	}
}

func TestFormulaireSiteGroupes(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	if _, err := d.DB.Exec(`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (2, 'Client Nord', 0)`); err != nil {
		t.Fatal(err)
	}
	b := faire(t, mux, admin, "GET", "/sites/2/edit", nil).Body.String()
	for _, m := range []string{`data-pick="groupes"`, `data-types="g"`, `name="groupes.g" value="1"`, "Région Est", "1 groupe", "Ajouter à un groupe"} {
		if !strings.Contains(b, m) {
			t.Errorf("formulaire : %q absent", m)
		}
	}
	// Adding without JS: nothing saved, input kept.
	w := faire(t, mux, admin, "POST", "/sites/2/edit", url.Values{"nom": {"Cabinet Est 2"}, "groupes.g": {"1"}, "pk": {"groupes:+g2"}})
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, `value="Cabinet Est 2"`) || !strings.Contains(b, `name="groupes.g" value="2"`) {
		t.Fatalf("ajout sans JS : %d", w.Code)
	}
	if compter(t, d, `SELECT COUNT(*) FROM sites WHERE nom = 'Cabinet Est 2'`) != 0 {
		t.Fatal("action du sélecteur enregistrée")
	}
	w = faire(t, mux, admin, "POST", "/sites/2/edit", url.Values{"nom": {"Cabinet Est"}, "groupes.g": {"2"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("enregistrer : %d", w.Code)
	}
	if compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours WHERE site_id = 2 AND groupe_id = 2`) != 1 ||
		compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours WHERE site_id = 2 AND groupe_id = 1`) != 0 {
		t.Error("groupes du site non appliqués")
	}
	// New site filed into a group right away.
	w = faire(t, mux, admin, "POST", "/sites/new", url.Values{"nom": {"Agence Ouest"}, "groupes.g": {"1"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d", w.Code)
	}
	if compter(t, d, `SELECT COUNT(*) FROM groupe_sites_en_cours gs JOIN sites s ON s.id = gs.site_id WHERE s.nom = 'Agence Ouest' AND gs.groupe_id = 1`) != 1 {
		t.Error("nouveau site hors du groupe")
	}
}

func TestListeSitesRecherche(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	b := faire(t, mux, admin, "GET", "/sites?q=nord", nil).Body.String()
	if !strings.Contains(b, "Clinique Nord") || strings.Contains(b, "Cabinet Est") || !strings.Contains(b, `value="nord"`) {
		t.Errorf("recherche par nom :\n%s", b)
	}
	// A group's name finds its sites.
	b = faire(t, mux, admin, "GET", "/sites?q=r%C3%A9gion", nil).Body.String()
	if !strings.Contains(b, `href="/sites/2"`) || strings.Contains(b, `href="/sites/1"`) {
		t.Errorf("recherche par groupe :\n%s", b)
	}
	// Columns: groups (admin), boxes, state, files; tabs.
	fa := d.Agents.(interface{ Connecter(int64) })
	fa.Connecter(4)
	b = faire(t, mux, admin, "GET", "/sites", nil).Body.String()
	for _, m := range []string{`href="/sites/groups/1">Région Est</a>`, "1 en ligne", `href="/sites/groups">Groupes`, `<span class="badge">3</span>`} {
		if !strings.Contains(b, m) {
			t.Errorf("liste : %q absent", m)
		}
	}
	// Technician: their sites, neither groups nor Groupes tab.
	b = faire(t, mux, marcNord, "GET", "/sites", nil).Body.String()
	if strings.Contains(b, "Cabinet Est") || strings.Contains(b, "/sites/groups") || !strings.Contains(b, "Clinique Nord") {
		t.Errorf("technicien :\n%s", b)
	}
	// Hostile search escaped.
	if b := faire(t, mux, admin, "GET", "/sites?q=%22%3E%3Cimg+src%3Dx+onerror%3Dalert(1)%3E", nil).Body.String(); strings.Contains(b, "<img") {
		t.Error("q non échappé")
	}
}

func TestListeSitesPages(t *testing.T) {
	d, mux := preparer(t)
	for i := 1; i <= 150; i++ {
		if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (?, ?, 0)`, 100+i, fmt.Sprintf("Agence %03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	b := faire(t, mux, admin, "GET", "/sites?q=agence", nil).Body.String()
	if !strings.Contains(b, "Agence 100") || strings.Contains(b, "Agence 101") || !strings.Contains(b, `href="/sites?page=2&amp;q=agence"`) {
		t.Errorf("page 1 :\n%s", b)
	}
	b = faire(t, mux, admin, "GET", "/sites?q=agence&page=2", nil).Body.String()
	if !strings.Contains(b, "Agence 101") || !strings.Contains(b, "Agence 150") || strings.Contains(b, "Agence 100<") {
		t.Errorf("page 2 :\n%s", b)
	}
}

func TestPanneauSite(t *testing.T) {
	d, mux := preparer(t)
	if _, err := d.DB.Exec(`INSERT INTO ports_console (boitier_id, port_id, adaptateur, repond, nom_lu) VALUES (4, 'console1', 1, 1, 'sw-nord')`); err != nil {
		t.Fatal(err)
	}
	b := faire(t, mux, admin, "GET", "/sites?sel=1", nil).Body.String()
	for _, m := range []string{`data-panneau>`, "Relais-04", `href="/sites/1"`, `href="/sites/1/files"`, `tr class="sel"`, `<span class="cn none">`, "sw-nord"} {
		if !strings.Contains(b, m) {
			t.Errorf("panneau : %q absent", m)
		}
	}
	for _, sel := range []string{"2", "abc", "99", `"><img src=x>`} {
		b := faire(t, mux, marcNord, "GET", "/sites?sel="+url.QueryEscape(sel), nil).Body.String()
		if strings.Contains(b, "data-panneau") || strings.Contains(b, "<img") {
			t.Errorf("sel=%q : panneau ouvert", sel)
		}
	}
}

func TestCarteARangerAdminSeul(t *testing.T) {
	d, mux := preparer(t)
	if b := faire(t, mux, admin, "GET", "/sites", nil).Body.String(); strings.Contains(b, "À ranger") {
		t.Error("carte vide affichée")
	}
	if _, err := d.DB.Exec(`INSERT INTO identifiants (id, nom, portee, cree_le, modifie_le, archive_le) VALUES (7, 'Ancien accès', 'global', 0, 0, 1)`); err != nil {
		t.Fatal(err)
	}
	b := faire(t, mux, admin, "GET", "/sites", nil).Body.String()
	for _, m := range []string{"À ranger", "Ancien accès", `action="/sites/credentials/file"`, `name="cid" value="7"`, "data-elevation"} {
		if !strings.Contains(b, m) {
			t.Errorf("carte : %q absent", m)
		}
	}
	if b := faire(t, mux, lea, "GET", "/sites", nil).Body.String(); strings.Contains(b, "Ancien accès") {
		t.Error("carte montrée à un technicien")
	}
}

// TestGroupeComptesDesactives: a group's disabled accounts are hidden
// behind the "Désactivés (N)" filter.
func TestGroupeComptesDesactives(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, actif, mdp_hash, cree_le) VALUES (6, 'otto@example.test', 'Otto', 'technicien', 0, 0, 'x', 0)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (6, 1, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := faire(t, mux, admin, "GET", "/sites/groups/1", nil).Body.String()
	if !strings.Contains(b, ">Marc</a>") || strings.Contains(b, ">Otto</a>") || !strings.Contains(b, `href="/sites/groups/1?disabled=1" aria-pressed="false">Désactivés (1)</a>`) {
		t.Error("compte désactivé listé par défaut, ou filtre absent")
	}
	if b := faire(t, mux, admin, "GET", "/sites/groups/1?disabled=1", nil).Body.String(); !strings.Contains(b, ">Otto</a>") {
		t.Error("filtre : compte désactivé absent")
	}
}
