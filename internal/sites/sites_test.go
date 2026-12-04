package sites

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/profils"
)

var (
	admin    = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	lea      = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", TousSites: true}
	marcNord = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Sites: []int64{1}}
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
		`INSERT INTO equipements (serie, nom, modele, version, site_id) VALUES
			('FOC2741X0AB', 'SW-CLINIQUE', 'C9200L-24P', 'IOS XE 17.9.4', 1),
			('FGL1111', 'RTR-CABINET', 'ISR 4331', '17.9', 2)`,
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

func TestFicheSite(t *testing.T) {
	_, mux := preparer(t)
	if w := faire(t, mux, marcNord, "GET", "/sites/2", nil); w.Code != 404 {
		t.Errorf("autre site : code %d", w.Code)
	}
	w := faire(t, mux, marcNord, "GET", "/sites/1", nil)
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	html := w.Body.String()
	for _, m := range []string{"Clinique Nord", "12 rue des Lilas", "Relais-04", "depuis le", "SW-CLINIQUE", "C9200L-24P", "Baie au sous-sol", "Relais-01", "→"} {
		if !strings.Contains(html, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if strings.Contains(html, "RTR-CABINET") {
		t.Error("équipement d'un autre site affiché")
	}
}

// TestFicheEquipements (jalon 6) : chaque équipement lu mène à sa fiche,
// avec sa série et ses connexions ; la carte mène à la liste du site
// (candidats, ajout à la main) ; un équipement candidat n'y est pas.
func TestFicheEquipements(t *testing.T) {
	d, mux := preparer(t)
	for _, q := range []string{
		`INSERT INTO equipement_connexions (equipement_id, type, boitier_id, port_id, source, declaree)
			SELECT id, 'console', 4, 'console1', 'console', 1 FROM equipements WHERE serie = 'FOC2741X0AB'`,
		`INSERT INTO equipements (serie, nom, site_id, candidat) VALUES ('CAND-9', 'PAS-LU', 1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var id int64
	if err := d.DB.QueryRow(`SELECT id FROM equipements WHERE serie = 'FOC2741X0AB'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	html := faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String()
	for _, m := range []string{`href="/equipment/` + strconv.FormatInt(id, 10) + `"`, "FOC2741X0AB", "console1", `href="/sites/1/equipment"`} {
		if !strings.Contains(html, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if strings.Contains(html, "PAS-LU") {
		t.Error("équipement candidat affiché")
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

func TestModelesDuSite(t *testing.T) {
	d, mux := preparer(t)
	bruno := int64(1)
	if _, err := profils.Enregistrer(context.Background(), d, profils.Acteur{ID: &bruno, Nom: "Bruno"}, profils.Cible{SiteID: ptr(1)}, 0,
		agentproto.Profil{Nom: "Atelier", Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "dhcp"}}}, "hub"); err != nil {
		t.Fatal(err)
	}
	corps := faire(t, mux, admin, "GET", "/sites/1", nil).Body.String()
	for _, attendu := range []string{"Modèles de profils réseau", "Atelier", `href="/sites/1/profiles/new"`, `action="/sites/1/profiles/`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("admin : %q absent", attendu)
		}
	}
	corps = faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String()
	if !strings.Contains(corps, "Atelier") || strings.Contains(corps, "/profiles/new") {
		t.Errorf("technicien : modèle absent ou modifiable")
	}
	if corps := faire(t, mux, admin, "GET", "/sites/2", nil).Body.String(); !strings.Contains(corps, "Aucun modèle") || strings.Contains(corps, "Atelier") {
		t.Errorf("modèle du Nord affiché à l'Est")
	}
}

func ptr(v int64) *int64 { return &v }

// La fiche d'un site montre le premier niveau de son arbre de fichiers et
// mène à la bibliothèque ; la consulter ne crée pas l'arbre.
func TestFicheFichiers(t *testing.T) {
	d, mux := preparer(t)
	b := faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String()
	if !strings.Contains(b, "<h4>Fichiers") || !strings.Contains(b, `href="/library?site=1"`) || !strings.Contains(b, "Aucun fichier") {
		t.Errorf("section Fichiers absente :\n%s", b)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM dossiers WHERE site_id = 1`).Scan(&n)
	if n != 0 {
		t.Fatal("la fiche a créé l'arbre")
	}
	ctx := context.Background()
	racine, err := bibliotheque.RacineSite(ctx, d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bibliotheque.CreerDossier(ctx, d, &racine, "Rapports"); err != nil {
		t.Fatal(err)
	}
	if _, err := bibliotheque.AjouterFichier(ctx, d, racine, "decouverte.md", strings.NewReader("# Réseau"), 1); err != nil {
		t.Fatal(err)
	}
	b = faire(t, mux, marcNord, "GET", "/sites/1", nil).Body.String()
	for _, attendu := range []string{`href="/library?folder=` + strconv.FormatInt(racine, 10) + `"`, "Rapports</a>", ">decouverte.md<", `href="/library/files/`} {
		if !strings.Contains(b, attendu) {
			t.Errorf("%q absent :\n%s", attendu, b)
		}
	}
	faire(t, mux, admin, "GET", "/sites/2", nil)
	d.DB.QueryRow(`SELECT COUNT(*) FROM dossiers WHERE site_id = 2`).Scan(&n)
	if n != 0 {
		t.Error("la fiche du site 2 a créé l'arbre")
	}
	b = faire(t, mux, admin, "GET", "/sites/2", nil).Body.String()
	if strings.Contains(b, "decouverte.md") {
		t.Error("fichier du site 1 sur la fiche du site 2")
	}
}
