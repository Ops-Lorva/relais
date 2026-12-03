package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/local"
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
