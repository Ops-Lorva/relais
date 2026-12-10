package sites

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestLiteBoxNotSentSiteFiles: the send panel does not offer a lite box and
// the send route refuses it with a 409, without anything sent.
func TestLiteBoxNotSentSiteFiles(t *testing.T) {
	d, mux := preparer(t)
	_, resultat, _ := fichiersSite(t, d)
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connecter(4)
	d.DB.Exec(`UPDATE boitiers SET mode = ? WHERE id = 4`, agentproto.ModeLite)
	fa.SetLite(4, agentproto.CapShell)
	b := faire(t, mux, marcNord, "GET", "/sites/1/files?side=send&f="+strconv.FormatInt(resultat, 10), nil).Body.String()
	if strings.Contains(b, `<option value="4">`) {
		t.Errorf("lite box offered:\n%s", b)
	}
	if w := faire(t, mux, marcNord, "POST", "/sites/1/files/"+strconv.FormatInt(resultat, 10)+"/send", url.Values{"boitier": {"4"}, "duree": {"2"}}); w.Code != http.StatusConflict {
		t.Errorf("send to a lite box: %d", w.Code)
	}
	if len(fa.Envois()) != 0 {
		t.Fatalf("sent: %+v", fa.Envois())
	}
}
