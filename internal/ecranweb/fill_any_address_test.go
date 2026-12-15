package ecranweb

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// TestFillAnyAddress: filling a credential follows the Web tab, which
// reaches any address: on a public address never declared on the box, the
// reveal's right (identifiants.voir) and elevation type it, and the
// journal line names the exact target. Without identifiants.voir, or
// without elevation, nothing reaches the screen.
func TestFillAnyAddress(t *testing.T) {
	b := newNavBench(t)
	srv, session := b.serverFactor(t, leaFill, "totp")
	elevation := b.elevate(t, session)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const pub = "74.95.233.166"
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/web?device=2&url="+pub+"&screen="+nonce,
		&websocket.DialOptions{Subprotocols: []string{auth.ProtocoleRelais, auth.ProtocoleElevation + elevation}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	readUntil(t, ws, "RFB 003.008\n")
	nav, _ := navOf(t, srv, 2, nonce)
	token := b.screen.sessions()[0].Token
	b.screen.state(token, screenproto.State{URL: "https://" + pub + ":8443/login"})
	navUntil(t, nav, "login page", func(m navMessage) bool { return m.State != nil && strings.HasPrefix(m.State.URL, "https://") })
	f := url.Values{"screen": {nonce}, "credential": {"10"}, "origin": {"https://" + pub + ":8443"}}

	sent := len(b.screen.received())
	srvLea, sLea := b.serverFactor(t, lea, "totp")
	if code, _ := fill(t, srvLea, 2, f, b.elevate(t, sLea)); code != http.StatusForbidden {
		t.Errorf("without identifiants.voir: %d", code)
	}
	if code, _ := fill(t, srv, 2, f, ""); code != http.StatusForbidden {
		t.Errorf("without elevation: %d", code)
	}
	if n := len(b.screen.received()); n != sent {
		t.Errorf("%d commands sent by refused fills", n-sent)
	}
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_credential_filled'`); n != 0 {
		t.Errorf("%d fill journal lines for refused fills", n)
	}

	code, body := fill(t, srv, 2, f, elevation)
	if code != http.StatusOK || !strings.Contains(body, `"fill":"done"`) {
		t.Fatalf("fill on %s: %d %s", pub, code, body)
	}
	b.waitCommand(t, func(c screenproto.Command) bool {
		return c.Op == "fill" && c.Origin == "https://"+pub+":8443" && c.User == "admin"
	})
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_credential_filled' AND boitier_id = 2 AND acteur_id = 2
		AND detail = 'Pare-feu · Clinique Nord · https://`+pub+`:8443'`); n != 1 {
		t.Errorf("%d fill journal lines naming the host", n)
	}
}
