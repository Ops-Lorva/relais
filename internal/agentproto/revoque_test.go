package agentproto_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestRefuserRevoque(t *testing.T) {
	w := httptest.NewRecorder()
	agentproto.RefuserRevoque(w)
	if w.Code != http.StatusUnauthorized || w.Header().Get("Content-Type") != "application/json" ||
		w.Header().Get("WWW-Authenticate") != "Bearer" || strings.TrimSpace(w.Body.String()) != `{"erreur":"revoque"}` {
		t.Fatalf("%d %v %q", w.Code, w.Header(), w.Body.String())
	}
}
