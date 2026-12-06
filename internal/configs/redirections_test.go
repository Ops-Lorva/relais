package configs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

var (
	adminEssai = &app.Utilisateur{ID: 1, Nom: "Admin", Role: "admin", TousSites: true}
	sudEssai   = &app.Utilisateur{ID: 3, Nom: "Tech Sud", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
)

func rediriger(mux http.Handler, chemin string, u *app.Utilisateur) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", chemin, nil), u), "fr"))
	return w
}

// TestRedirectionsConfigsSansContenu : chaque ancienne adresse des
// configurations mène en 301 à une page, jamais à un contenu : la fiche
// Fichiers du site avec le fichier en évidence si l'utilisateur voit le
// site, la fiche du fichier pour une configuration sans site (admin),
// sinon la liste des sites. Une ancienne action (POST) n'existe plus.
func TestRedirectionsConfigsSansContenu(t *testing.T) {
	d := base061(t)
	if err := Convertir(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, d)
	fichier := func(config int64) string {
		var f int64
		if err := d.DB.QueryRow(`SELECT fichier_id FROM configs_fichiers WHERE config_id = ?`, config).Scan(&f); err != nil {
			t.Fatal(err)
		}
		return strconv.FormatInt(f, 10)
	}
	for _, cas := range []struct {
		chemin string
		u      *app.Utilisateur
		cible  string
	}{
		{"/configs", adminEssai, "/sites"},
		{"/configs?equipment=1", adminEssai, "/sites"},
		{"/configs/compare?de=1&a=2", adminEssai, "/sites"},
		{"/configs/1", adminEssai, "/sites/1/files?f=" + fichier(1)},
		{"/configs/1/download", adminEssai, "/sites/1/files?f=" + fichier(1)},
		{"/configs/1/download/clear", adminEssai, "/sites/1/files?f=" + fichier(1)},
		{"/configs/1/secrets", adminEssai, "/sites/1/files?f=" + fichier(1)},
		{"/configs/4", sudEssai, "/sites/2/files?f=" + fichier(4)},
		{"/configs/1", sudEssai, "/sites"}, // site invisible : rien révélé
		{"/configs/6", adminEssai, "/library/files/" + fichier(6)},
		{"/configs/6", sudEssai, "/sites"}, // sans site : admin seulement
		{"/configs/99", adminEssai, "/sites"},
		{"/configs/x", adminEssai, "/sites"},
	} {
		w := rediriger(mux, cas.chemin, cas.u)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != cas.cible {
			t.Errorf("%s (%s) : %d %q, attendu %q", cas.chemin, cas.u.Nom, w.Code, w.Header().Get("Location"), cas.cible)
		}
		if b := w.Body.String(); strings.Contains(b, "hostname") || strings.Contains(b, "secret") {
			t.Errorf("%s : contenu servi", cas.chemin)
		}
		if strings.Contains(w.Header().Get("Location"), "download") {
			t.Errorf("%s : redirigé vers un contenu", cas.chemin)
		}
	}
	r := httptest.NewRequest("POST", "/configs/5/classify", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.ConnecterComme(r, adminEssai))
	if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST classify : %d", w.Code)
	}
}
