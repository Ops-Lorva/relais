package executions

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestLiteBoxRunsNoScripts: every script route of a lite box answers 409,
// even called directly, without anything sent, and the box is not offered
// when choosing where to run a script.
func TestLiteBoxRunsNoScripts(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 1`)
	b.fa.SetLite(1, agentproto.CapShell, agentproto.CapTCP)
	for _, chemin := range []string{"/devices/1/scripts", "/devices/1/scripts/10"} {
		if w := obtenir(b.hub(lea), chemin); w.Code != http.StatusConflict {
			t.Errorf("GET %s: %d", chemin, w.Code)
		}
	}
	for _, chemin := range []string{"/devices/1/scripts/10", "/devices/1/scripts/11/reread", "/devices/1/terminal/backup?c=console1"} {
		if w := poster(b.hub(lea), chemin, url.Values{"connexion": {"console:console1"}}); w.Code != http.StatusConflict {
			t.Errorf("POST %s: %d", chemin, w.Code)
		}
	}
	for _, e := range b.fa.Envois() {
		if e.BoitierID == 1 {
			t.Fatalf("sent %s to the lite box", e.Message.Type)
		}
	}
	corps := obtenir(b.hub(bruno), "/scripts/10/runs/new").Body.String()
	if strings.Contains(corps, `href="/devices/1/scripts/10"`) || !strings.Contains(corps, `href="/devices/2/scripts/10"`) {
		t.Errorf("box choice:\n%s", corps)
	}
	if w := obtenir(b.hub(bruno), "/scripts/10/runs/new?boitier=1"); w.Code == http.StatusSeeOther {
		t.Errorf("box choice redirects to the lite box: %q", w.Header().Get("Location"))
	}
}
