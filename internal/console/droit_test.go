package console

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Ops-Lorva/relais/internal/droits"
)

// TestOngletTerminalSansDroit: without console.ouvrir nor ssh.declare,
// the Terminal tab answers 403 by direct address, whatever the
// connection; one of the two opens it.
func TestOngletTerminalSansDroit(t *testing.T) {
	b := nouveauBanc(t)
	sans := *lea
	sans.Droits = droits.Technicien()
	delete(sans.Droits, droits.ConsoleOuvrir)
	delete(sans.Droits, droits.SSHDeclare)
	for _, chemin := range []string{"/devices/1/terminal", "/devices/1/terminal?c=shell", "/devices/1/terminal?c=console1"} {
		w := httptest.NewRecorder()
		b.hub(&sans).ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", chemin, w.Code)
		}
	}
	ssh := sans
	ssh.Droits = droits.Technicien()
	delete(ssh.Droits, droits.ConsoleOuvrir)
	w := httptest.NewRecorder()
	b.hub(&ssh).ServeHTTP(w, httptest.NewRequest("GET", "/devices/1/terminal", nil))
	if w.Code != http.StatusOK {
		t.Errorf("with ssh.declare: %d", w.Code)
	}
}
