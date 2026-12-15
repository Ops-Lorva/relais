package bibliotheque

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// Guard of the site folders: Léa (technician of site 1 only) sees nothing
// of site 2, neither through the page nor through an action route.

// lea3 only sees site 1.
var lea3 = &app.Utilisateur{ID: 3, Nom: "Lea", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}

// gardeSites prepares two sites, Léa on site 1, an online box at site 1,
// the tree of each site (root, "Rapports") with a file, a "Cisco" library
// folder, and returns the identifiers.
type gardeSites struct {
	cisco                      int64 // library folder
	racine1, racine2, rapports int64 // roots of sites 1 and 2, subfolder of site 2
	fichier1, fichier2         int64 // files of sites 1 and 2
}

func preparerGarde(t *testing.T) (*app.Deps, *http.ServeMux, gardeSites) {
	t.Helper()
	d, mux := hub(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (3, 'lea3@example.test', 'Lea', 'technicien', 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (3, 1)`,
		`INSERT INTO boitiers (id, nom, site_id, cree_le) VALUES (4, 'Relais-04', 1, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d.Agents.(*apptest.FauxAgents).Connecter(4)
	var g gardeSites
	g.cisco = dossier(t, d, nil, "Cisco")
	inserer := func(site int64, parent any, nom string) int64 {
		res, err := d.DB.Exec(`INSERT INTO dossiers (parent_id, nom, site_id, cree_le) VALUES (?, ?, ?, 0)`, parent, nom, site)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	g.racine1 = inserer(1, nil, "")
	g.racine2 = inserer(2, nil, "")
	g.rapports = inserer(2, g.racine2, "Rapports")
	var err error
	if g.fichier1, err = AjouterFichier(context.Background(), d, g.racine1, "nord.md", strings.NewReader("nord"), admin.ID); err != nil {
		t.Fatal(err)
	}
	if g.fichier2, err = AjouterFichier(context.Background(), d, g.rapports, "est-secret.md", strings.NewReader("est"), admin.ID); err != nil {
		t.Fatal(err)
	}
	return d, mux, g
}

func lire(mux http.Handler, chemin string, u *app.Utilisateur) *httptest.ResponseRecorder {
	return servir(mux, httptest.NewRequest("GET", chemin, nil), u)
}

func TestGardeArbre(t *testing.T) {
	_, mux, g := preparerGarde(t)
	for _, chemin := range []string{"/library", "/library?folder=" + id(g.cisco), "/library?folder=" + id(g.racine1), "/library/files/" + id(g.fichier1)} {
		w := lire(mux, chemin, lea3)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s : %d", chemin, w.Code)
		}
		if b := w.Body.String(); strings.Contains(b, "Rapports") || strings.Contains(b, "folder="+id(g.racine2)+`"`) {
			t.Errorf("GET %s : arbre du site 2 visible :\n%s", chemin, b)
		}
	}
	if w := lire(mux, "/library?folder="+id(g.rapports), admin); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "est-secret.md") {
		t.Errorf("l'admin n'ouvre pas le dossier du site 2 : %d", w.Code)
	}
}

func TestGardeListe(t *testing.T) {
	_, mux, g := preparerGarde(t)
	for _, dos := range []int64{g.racine2, g.rapports} {
		if w := lire(mux, "/library?folder="+id(dos), lea3); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "est-secret.md") {
			t.Errorf("dossier %d du site 2 : %d", dos, w.Code)
		}
	}
	if w := lire(mux, "/library?folder="+id(g.racine1), lea3); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "nord.md") {
		t.Errorf("dossier du site 1 : %d", w.Code)
	}
}

func TestGardeTousSites(t *testing.T) {
	_, mux, g := preparerGarde(t)
	for _, u := range []*app.Utilisateur{admin, technicien} { // technician: all sites
		if w := lire(mux, "/library?folder="+id(g.rapports), u); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "est-secret.md") {
			t.Errorf("%s : dossier du site 2 : %d", u.Nom, w.Code)
		}
		if w := lire(mux, "/library/files/"+id(g.fichier2)+"/download", u); w.Code != http.StatusOK {
			t.Errorf("%s : téléchargement : %d", u.Nom, w.Code)
		}
	}
}

func TestGardeLecture(t *testing.T) {
	_, mux, g := preparerGarde(t)
	if w := lire(mux, "/library/files/"+id(g.fichier2), lea3); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "est-secret.md") {
		t.Errorf("fiche d'un fichier du site 2 : %d", w.Code)
	}
}

func TestGardeTelechargement(t *testing.T) {
	_, mux, g := preparerGarde(t)
	if w := lire(mux, "/library/files/"+id(g.fichier2)+"/download", lea3); w.Code != http.StatusNotFound || w.Body.String() == "est" {
		t.Errorf("téléchargement d'un fichier du site 2 : %d", w.Code)
	}
	if w := lire(mux, "/library/files/"+id(g.fichier1)+"/download", lea3); w.Code != http.StatusOK || w.Body.String() != "nord" {
		t.Errorf("téléchargement d'un fichier du site 1 : %d", w.Code)
	}
}

func TestGardeEnvoiVersBoitier(t *testing.T) {
	d, mux, g := preparerGarde(t)
	if w := poster(mux, "/library/files/"+id(g.fichier2)+"/send", url.Values{"boitier": {"4"}, "duree": {"2"}}, lea3); w.Code != http.StatusNotFound {
		t.Errorf("envoi d'un fichier du site 2 : %d", w.Code)
	}
	if e := d.Agents.(*apptest.FauxAgents).Envois(); len(e) != 0 {
		t.Errorf("envois : %+v", e)
	}
}

// ecritures are the write routes, each with a form that targets site 2's
// tree; Léa changes nothing there.
func ecritures(g gardeSites) map[string]url.Values {
	return map[string]url.Values{
		"/library/folders": {"parent": {id(g.rapports)}, "nom": {"Intrus"}},
		"/library/folders/" + id(g.rapports) + "/rename": {"nom": {"Intrus"}},
		"/library/folders/" + id(g.rapports) + "/move":   {"parent": {id(g.racine1)}},
		"/library/folders/" + id(g.cisco) + "/move":      {"parent": {id(g.rapports)}},
		"/library/folders/" + id(g.rapports) + "/delete": {},
		"/library/files/" + id(g.fichier2):               {"type": {"Autre"}, "notes": {"Intrus"}},
		"/library/files/" + id(g.fichier2) + "/move":     {"dossier": {id(g.racine1)}},
		"/library/files/" + id(g.fichier1) + "/move":     {"dossier": {id(g.rapports)}},
	}
}

// etat summarises site 2's tree to check that a route changed nothing
// there.
func etat(t *testing.T, d *app.Deps) string {
	t.Helper()
	var s string
	if err := d.DB.QueryRow(`SELECT IFNULL(group_concat(x, ';'), '') FROM (
		SELECT 'd' || id || ':' || IFNULL(parent_id, 0) || ':' || nom || ':' || IFNULL(site_id, 0) AS x FROM dossiers
		UNION ALL SELECT 'f' || id || ':' || dossier_id || ':' || nom || ':' || IFNULL(notes, '') FROM fichiers ORDER BY 1)`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestGardeEcritures(t *testing.T) {
	d, mux, g := preparerGarde(t)
	avant := etat(t, d)
	for chemin, v := range ecritures(g) {
		if w := poster(mux, chemin, v, lea3); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
			t.Errorf("POST %s : %d", chemin, w.Code)
		}
	}
	if apres := etat(t, d); apres != avant {
		t.Errorf("arbre modifié :\n%s\n%s", avant, apres)
	}
}

func TestGardeGlisserDeposer(t *testing.T) {
	d, mux, g := preparerGarde(t)
	avant := etat(t, d)
	for _, v := range []url.Values{
		{"dossier": {id(g.rapports)}, "vers": {id(g.racine1)}},
		{"fichier": {id(g.fichier2)}, "vers": {id(g.racine1)}},
		{"fichier": {id(g.fichier1)}, "vers": {id(g.rapports)}},
	} {
		if w := poster(mux, "/library/move", v, lea3); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
			t.Errorf("glisser %v : %d", v, w.Code)
		}
	}
	if apres := etat(t, d); apres != avant {
		t.Errorf("arbre modifié :\n%s\n%s", avant, apres)
	}
}

func TestGardeEnvoiFichier(t *testing.T) {
	d, mux, g := preparerGarde(t)
	if w := servir(mux, requeteEnvoi(t, g.rapports, "intrus.bin", []byte("x")), lea3); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Errorf("envoi : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 2 {
		t.Errorf("%d fichiers", n)
	}
}

// A file source is not copied into the tree of an invisible site.
func TestGardeCopieSource(t *testing.T) {
	d, mux, g := preparerGarde(t)
	el := elementFichier(t, d, "Modèles", true)
	if w := poster(mux, "/scripts/files/"+id(el)+"/copy", url.Values{"dossier": {id(g.rapports)}}, lea3); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Errorf("copie : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 2 {
		t.Errorf("%d fichiers", n)
	}
}

// The package's functions check visibility themselves: a caller who
// forgets the guard (another page, a future write right) neither reads
// nor writes the tree of an invisible site.
func TestGardeFonctions(t *testing.T) {
	d, _, g := preparerGarde(t)
	ctx := context.Background()
	if err := DossierVisible(ctx, d, lea3, g.rapports); err == nil {
		t.Error("dossier du site 2 visible")
	}
	if err := FichierVisible(ctx, d, lea3, g.fichier2); err == nil {
		t.Error("fichier du site 2 visible")
	}
	for _, x := range []int64{g.cisco, g.racine1} {
		if err := DossierVisible(ctx, d, lea3, x); err != nil {
			t.Errorf("dossier %d : %v", x, err)
		}
	}
	if err := FichierVisible(ctx, d, lea3, g.fichier1); err != nil {
		t.Errorf("fichier du site 1 : %v", err)
	}
	for _, u := range []*app.Utilisateur{admin, technicien} {
		if err := DossierVisible(ctx, d, u, g.rapports); err != nil {
			t.Errorf("%s : %v", u.Nom, err)
		}
	}
	if err := DossierVisible(ctx, d, nil, g.cisco); err == nil {
		t.Error("utilisateur nul")
	}
}

// TestGardeTelechargementSansFichiersSite: a file of a site's tree is not
// downloaded without fichiers.site; a library file still is.
func TestGardeTelechargementSansFichiersSite(t *testing.T) {
	d, mux, g := preparerGarde(t)
	sans := droits.Technicien()
	delete(sans, droits.FichiersSite)
	lou := &app.Utilisateur{ID: 3, Nom: "Lea", Role: "technicien", Droits: sans, Sites: []int64{1}}
	for _, p := range []string{"/download", "/download?view=1"} {
		if w := lire(mux, "/library/files/"+id(g.fichier1)+p, lou); w.Code != http.StatusForbidden || w.Body.String() == "nord" {
			t.Errorf("fichier du site 1 %s : %d", p, w.Code)
		}
	}
	cisco, err := AjouterFichier(context.Background(), d, g.cisco, "ios.txt", strings.NewReader("ios"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w := lire(mux, "/library/files/"+id(cisco)+"/download", lou); w.Code != http.StatusOK || w.Body.String() != "ios" {
		t.Errorf("fichier de la bibliothèque : %d", w.Code)
	}
}
