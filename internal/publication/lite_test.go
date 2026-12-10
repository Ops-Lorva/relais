package publication

import (
	"bytes"
	"log"
	"net/url"
	"os"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestLiteBoxGetsNoScriptsNorKeys: a lite box receives neither the signing
// key nor the script list, at its connection or when a script is
// published, and nothing is logged; the full box next to it does.
func TestLiteBoxGetsNoScriptsNorKeys(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	b.d.DB.Exec(`UPDATE boitiers SET mode = ? WHERE id = 4`, agentproto.ModeLite)
	b.agents.SetLite(4, agentproto.CapShell)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	b.agents.Connecter(4)
	b.agents.Connecter(5)
	b.publier(url.Values{"cible": {"tous"}})
	for _, typ := range []string{agentproto.TScripts, agentproto.TClePublication} {
		if n := len(b.messages(4, typ)); n != 0 {
			t.Errorf("lite box: %d %s message(s)", n, typ)
		}
		if len(b.messages(5, typ)) == 0 {
			t.Errorf("full box: no %s", typ)
		}
	}
	if buf.Len() != 0 {
		t.Fatalf("logged: %s", buf.String())
	}
}
