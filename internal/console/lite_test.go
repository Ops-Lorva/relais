package console

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/executions"
)

// TestLiteBoxTerminalOffersNoScripts: on a lite box, the Terminal tab keeps
// its terminal but offers no script: neither action bar nor panel, even
// with side asked in the address.
func TestLiteBoxTerminalOffersNoScripts(t *testing.T) {
	b := nouveauBanc(t)
	connexionsDeTest(t, b)
	b.d.DB.Exec(`UPDATE boitiers SET mode = ? WHERE id = 1`, agentproto.ModeLite)
	b.d.Agents.(*apptest.FauxAgents).SetLite(1, agentproto.CapShell, agentproto.CapTCP)
	b.mux = http.NewServeMux()
	Register(b.mux, b.d)
	executions.Register(b.mux, b.d)
	for _, u := range []string{"/devices/1/terminal?c=shell", "/devices/1/terminal?c=shell&side=run", "/devices/1/terminal?c=ssh%3A192.0.2.10&side=run"} {
		code, corps := b.page(t, u)
		if code != http.StatusOK {
			t.Fatalf("%s: %d", u, code)
		}
		for _, m := range []string{"actbar", "side=run", "Lancer un script", "has-side", `class="side"`} {
			if strings.Contains(corps, m) {
				t.Errorf("%s: %q offered on a lite box", u, m)
			}
		}
	}
	if _, corps := b.page(t, "/devices/1/terminal?c=shell"); !strings.Contains(corps, `data-type="shell"`) {
		t.Error("lite box: shell terminal missing")
	}
}
