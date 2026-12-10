package outils

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestLiteToolNotAnnouncedRefused: a tool the lite box did not announce is
// refused by the launch route even called directly, without anything
// sent; an announced one goes through.
func TestLiteToolNotAnnouncedRefused(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 1`)
	b.fa.SetLite(1, agentproto.CapShell, agentproto.CapTCP, agentproto.CapToolPing, agentproto.CapToolDNS)
	w := poster(b.hub(lea), "/devices/1/tools/traceroute", url.Values{"cible": {"192.0.2.1"}})
	if w.Code != http.StatusConflict {
		t.Fatalf("traceroute on a lite box without it: %d", w.Code)
	}
	if n := len(b.lancements()); n != 0 {
		t.Fatalf("%d tools sent", n)
	}
	b.lancer(lea, 1, "ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	if n := len(b.lancements()); n != 1 {
		t.Fatalf("%d tools sent", n)
	}
}

// TestLiteToolsPageOffersAnnouncedTools: the selector only offers the
// announced tools of a lite box; a full box keeps all of them.
func TestLiteToolsPageOffersAnnouncedTools(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 1`)
	b.fa.SetLite(1, agentproto.CapShell, agentproto.CapToolPing, agentproto.CapToolDNS)
	get := func(id int64, q string) string {
		return servir(b.hub(bruno), httptest.NewRequest("GET", fmt.Sprintf("/devices/%d/tools%s", id, q), nil)).Body.String()
	}
	html := get(1, "?t=scan")
	for tool, offered := range map[string]bool{"ping": true, "dns": true, "traceroute": false, "scan": false, "capture": false} {
		if strings.Contains(html, "/devices/1/tools?t="+tool+`"`) != offered {
			t.Errorf("lite box, tool %s offered = %v", tool, !offered)
		}
	}
	if strings.Contains(html, `action="/devices/1/tools/scan"`) {
		t.Error("lite box: scan form shown")
	}
	full := get(2, "")
	for _, tool := range ordreOutils {
		if !strings.Contains(full, "/devices/2/tools?t="+tool+`"`) {
			t.Errorf("full box without %s", tool)
		}
	}
}
