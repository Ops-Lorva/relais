package anciennes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

// Accounts as the session loads them (sites_visibles): every limited
// technician sees the default site of the reference database (4, created
// by migration 800).
var (
	admin     = &app.Utilisateur{ID: 1, Nom: "Admin", Role: "admin", TousSites: true}
	techNord  = &app.Utilisateur{ID: 3, Nom: "Tech Nord", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1, 4}}
	techSud   = &app.Utilisateur{ID: 4, Nom: "Tech Sud", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2, 4}}
	techTous  = &app.Utilisateur{ID: 2, Nom: "Tech", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	sansSites = &app.Utilisateur{ID: 5, Nom: "Sans site", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{4}}
)

// base061 opens the 0.6.1 reference database with all migrations: the
// inventory is in archive_*.
func base061(t *testing.T) *app.Deps {
	t.Helper()
	chemin, dossier := storetest.Charger(t)
	db, err := store.Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &app.Deps{DB: db, Cles: storetest.Cle(t), Cfg: app.Config{Donnees: dossier}}
}

// TestRedirectionsInventaire: each old inventory address (GET) leads with
// a 301 to a page that exists: the box's terminal on the device's
// connection (console port, otherwise address declared on the box) if the
// user sees the box, otherwise the site's sheet if they see the site,
// otherwise the list of boxes; nothing is revealed outside the rights.
// The old actions (POST) no longer exist (404).
func TestRedirectionsInventaire(t *testing.T) {
	d := base061(t)
	mux := http.NewServeMux()
	Register(mux, d)
	for _, c := range []struct {
		chemin string
		u      *app.Utilisateur
		cible  string
	}{
		{"/equipment", admin, "/devices"},
		{"/equipment?device=1", admin, "/devices/1"},
		{"/equipment?device=1", techSud, "/devices"}, // box of another site
		{"/equipment?device=4", admin, "/devices"},   // revoked
		{"/equipment?device=x", admin, "/devices"},
		// sw-nord-01: console1 of relais-nord.
		{"/equipment/1", admin, "/devices/1/terminal?c=console1"},
		{"/equipment/1/storage", techNord, "/devices/1/terminal?c=console1"},
		{"/equipment/1", techSud, "/devices"},
		// sw-nord-02: address 192.0.2.12 declared on relais-nord.
		{"/equipment/2", techTous, "/devices/1/terminal?c=ssh%3A192.0.2.12"},
		// rt-sud-01: without a box, site Sud.
		{"/equipment/3", techSud, "/sites/2"},
		{"/equipment/3", techNord, "/devices"},
		// sw-sud-02: address seen by the scan, not declared: the terminal.
		{"/equipment/4", techSud, "/devices/2/terminal"},
		// sw-libre-01: box without a site in 0.6.1, filed under the default site
		// (800), visible to every technician.
		{"/equipment/5", admin, "/devices/3/terminal?c=ssh%3A203.0.113.31"},
		{"/equipment/5", sansSites, "/devices/3/terminal?c=ssh%3A203.0.113.31"},
		{"/equipment/3", sansSites, "/devices"},
		{"/equipment/999", admin, "/devices"},
		{"/equipment/abc", admin, "/devices"},
		{"/equipment/-1/storage", admin, "/devices"},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", c.chemin, nil), c.u), "fr"))
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != c.cible {
			t.Errorf("%s (%s) : %d %q, %q attendu", c.chemin, c.u.Nom, w.Code, w.Header().Get("Location"), c.cible)
		}
	}
	for _, p := range []string{"/equipment/1/reread", "/equipment/1/storage/read", "/equipment/1/storage/delete",
		"/sites/1/equipment/candidates/1/retire"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, apptest.ConnecterComme(httptest.NewRequest("POST", p, nil), admin))
		if w.Code != http.StatusNotFound {
			t.Errorf("POST %s : %d", p, w.Code)
		}
	}
}
