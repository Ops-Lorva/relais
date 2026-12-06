package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// TestStatiqueDuHub : la page du boîtier sert la feuille de style du hub.
func TestStatiqueDuHub(t *testing.T) {
	h := Nouveau(&local.Faux{}, t.TempDir())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/static/relais.css", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("code %d, type %q", w.Code, w.Header().Get("Content-Type"))
	}
}

// TestIconeDuHub : la page du boîtier déclare l'icône du hub, servie par
// l'agent lui-même (même FS embarqué que la feuille de style).
func TestIconeDuHub(t *testing.T) {
	h := Nouveau(&local.Faux{}, t.TempDir())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/static/favicon.svg", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("icône : code %d, type %q", w.Code, w.Header().Get("Content-Type"))
	}
	c := nouveauClient(t, Nouveau(fauxTest(), t.TempDir()), "wifi")
	contient(t, c.get("/").Body.String(), `<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">`)
}

// TestPolicesPrechargees : la page locale charge sa feuille et ses polices
// principales à l'adresse versionnée, comme le hub.
func TestPolicesPrechargees(t *testing.T) {
	h := Nouveau(&local.Faux{}, t.TempDir())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/connexion", nil))
	corps := w.Body.String()
	for _, m := range []string{`<link rel="stylesheet" href="` + statique.Adresse("relais.css") + `">`,
		`<link rel="preload" href="` + statique.Adresse("fonts/barlow-latin-400-normal.woff2") + `" as="font" type="font/woff2" crossorigin>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("page locale sans %q", m)
		}
	}
	for _, f := range []string{"barlow-latin-500", "barlow-latin-600", "barlow-latin-700", "barlow-semi-condensed-latin-600", "barlow-semi-condensed-latin-700", "jetbrains-mono-latin-400", "jetbrains-mono-latin-600"} {
		if !strings.Contains(corps, `<link rel="preload" href="`+statique.Adresse("fonts/"+f+"-normal.woff2")+`" as="font"`) {
			t.Errorf("police %s non préchargée", f)
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", statique.Adresse("fonts/barlow-latin-400-normal.woff2"), nil))
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("police versionnée : %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
}
