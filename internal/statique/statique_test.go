package statique

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFS(t *testing.T) {
	if _, err := FS.ReadFile("static/relais.css"); err != nil {
		t.Fatal(err)
	}
}

func TestHandlerSansListe(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/static/", Handler())
	for chemin, code := range map[string]int{"/static/relais.css": 200, "/static/": 404, "/static/js/": 404} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code != code {
			t.Errorf("%s : code %d, attendu %d", chemin, w.Code, code)
		}
		if code == 404 && strings.Contains(w.Body.String(), ".js") {
			t.Errorf("%s : liste des fichiers affichée", chemin)
		}
	}
}
