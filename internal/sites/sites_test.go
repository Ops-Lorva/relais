package sites

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

var (
	admin    = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	lea      = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	marcNord = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
)

func preparer(t *testing.T) (*app.Deps, *http.ServeMux) {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@exemple.fr', 'Bruno', 'admin', 1, 'x', 0)`,
		`INSERT INTO sites (id, nom, adresse, contact, notes, cree_le) VALUES
			(1, 'Clinique Nord', '12 rue des Lilas', 'Léa', 'Baie au sous-sol', 0),
			(2, 'Cabinet Est', '', '', '', 0)`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (4, 'Relais-04', 1), (1, 'Relais-01', 2)`,
		`INSERT INTO boitier_sites (boitier_id, site_id, du, au) VALUES
			(1, 1, 1000, 2000), (1, 2, 2000, NULL), (4, 1, 3000, NULL)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	Register(mux, d)
	return d, mux
}

func faire(t *testing.T, mux http.Handler, u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(methode, chemin, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(methode, chemin, nil)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
	return w
}

func TestCreerSite(t *testing.T) {
	d, mux := preparer(t)
	if w := faire(t, mux, lea, "POST", "/sites/new", url.Values{"nom": {"Pharmacie Centre"}}); w.Code != 403 {
		t.Errorf("technicien : code %d", w.Code)
	}
	w := faire(t, mux, admin, "POST", "/sites/new", url.Values{"nom": {"Pharmacie Centre"}, "adresse": {"3 place du Marché"}})
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/sites/") {
		t.Fatalf("code %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM sites WHERE nom = 'Pharmacie Centre' AND adresse = '3 place du Marché'`).Scan(&n)
	if n != 1 {
		t.Errorf("%d site(s) créé(s)", n)
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE acteur_id = 1 AND action = 'sites.audit.created' AND detail = 'Pharmacie Centre'`).Scan(&n)
	if n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}
	w = faire(t, mux, admin, "POST", "/sites/new", url.Values{"nom": {"Clinique Nord"}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Ce nom existe déjà") {
		t.Errorf("nom en double : code %d", w.Code)
	}
	if _, err := Creer(t.Context(), d, Site{Nom: "  "}); err == nil {
		t.Error("nom vide accepté")
	}
}

func TestModifierSite(t *testing.T) {
	d, mux := preparer(t)
	if w := faire(t, mux, lea, "GET", "/sites/1/edit", nil); w.Code != 403 {
		t.Errorf("technicien : code %d", w.Code)
	}
	if html := faire(t, mux, admin, "GET", "/sites/1/edit", nil).Body.String(); !strings.Contains(html, "12 rue des Lilas") {
		t.Error("formulaire non pré-rempli avec le site")
	}
	w := faire(t, mux, admin, "POST", "/sites/1/edit", url.Values{"nom": {"Cabinet Est"}})
	if !strings.Contains(w.Body.String(), "Ce nom existe déjà") {
		t.Error("nom en double accepté")
	}
	w = faire(t, mux, admin, "POST", "/sites/1/edit", url.Values{"nom": {"Clinique Nord"}, "notes": {"Badge à l'accueil"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("code %d", w.Code)
	}
	var notes string
	d.DB.QueryRow(`SELECT notes FROM sites WHERE id = 1`).Scan(&notes)
	if notes != "Badge à l'accueil" {
		t.Errorf("notes = %q", notes)
	}
}

func TestListeSites(t *testing.T) {
	_, mux := preparer(t)
	html := faire(t, mux, marcNord, "GET", "/sites", nil).Body.String()
	if !strings.Contains(html, "Clinique Nord") || strings.Contains(html, "Cabinet Est") {
		t.Error("technicien limité : mauvais sites listés")
	}
	if strings.Contains(html, `href="/sites/new"`) {
		t.Error("technicien : bouton Nouveau site visible")
	}
	if !strings.Contains(faire(t, mux, admin, "GET", "/sites", nil).Body.String(), `href="/sites/new"`) {
		t.Error("admin : bouton Nouveau site absent")
	}
}

// TestFicheSansInventaire (refonte 0.7) : la fiche d'un site ne montre
// plus d'équipements relevés. Son onglet Équipements mène à la
// documentation saisie à la main (internal/docsite).
func TestFicheSansInventaire(t *testing.T) {
	_, mux := preparer(t)
	html := faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String()
	for _, m := range []string{"/equipment/candidates", "Équipements vus", "Aucun équipement"} {
		if strings.Contains(html, m) {
			t.Errorf("fiche avec %q", m)
		}
	}
}

// TestApercuDocumente : l'aperçu résume la documentation du site, réseaux
// avec leur charge, équipements par type, baies.
func TestApercuDocumente(t *testing.T) {
	d, mux := preparer(t)
	if strings.Contains(faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String(), "/sites/1/networks") == false {
		t.Fatal("onglet Réseaux absent")
	}
	for _, q := range []string{
		`INSERT INTO site_reseaux (id, site_id, nom, vlan, sous_reseau, passerelle, cree_le, modifie_le) VALUES (1, 1, 'Gestion', 100, '10.60.0.0/24', '10.60.0.1', 1, 1)`,
		`INSERT INTO site_baies (id, site_id, nom, hauteur, cree_le, modifie_le) VALUES (1, 1, 'B-01', 24, 1, 1), (2, 1, 'B-02', 12, 1, 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, adresse, baie_id, position_u, hauteur_u, cree_le, modifie_le) VALUES (1, 1, 'SW-01', 'switch', '10.60.0.10', 1, 1, 2, 1, 1), (2, 1, 'SW-02', 'switch', '10.60.0.11', NULL, NULL, 1, 1, 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, support, cree_le, modifie_le) VALUES (3, 1, 'PF-01', 'panneau', 'fibre-duplex', 1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	html := faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String()
	for _, m := range []string{`href="/sites/1/networks/1"`, "10.60.0.0/24", `<span class="mono num">1 %</span>`, "<span>Switch</span>", "<span>Panneau fibre duplex</span>",
		"Unités occupées", `>2/36 U</span>`, `href="/sites/1/racks/1"`, `>2/24 U</span>`} {
		if !strings.Contains(html, m) {
			t.Errorf("aperçu sans %q", m)
		}
	}
	if strings.Contains(html, `href="/sites/1/racks/2"`) {
		t.Error("baie vide listée")
	}
}

// TestSitesLangues : liste et formulaire suivent la langue de la requête.
func TestSitesLangues(t *testing.T) {
	_, mux := preparer(t)
	for langue, attendus := range map[string][]string{
		"en": {"New site", "Address", "Devices", "This name already exists"},
		"es": {"Nuevo sitio", "Dirección", "Equipos", "Este nombre ya existe"},
	} {
		html := ""
		for _, r := range []*http.Request{
			httptest.NewRequest("GET", "/sites", nil),
			httptest.NewRequest("POST", "/sites/new", strings.NewReader("nom=Cabinet+Est")),
		} {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, admin), langue))
			html += w.Body.String()
		}
		for _, m := range attendus {
			if !strings.Contains(html, m) {
				t.Errorf("%s : %q absent", langue, m)
			}
		}
	}
}

func ptr(v int64) *int64 { return &v }
