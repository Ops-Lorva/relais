package ecranweb

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// TestAuthRefusals: /web/auth without web.ouvrir, with the reveal's right
// and an elevation, is refused: nothing sent, nothing journaled. A hostile
// realm reaches the journal quoted, without control characters. A
// credential relais-screen does not take gets a second journal line.
func TestAuthRefusals(t *testing.T) {
	logs := captureLog(t)
	b := newNavBench(t)
	srv, session := b.serverFactor(t, leaFill, "totp")
	elevation := b.elevate(t, session)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/web?device=2&url=http://192.168.1.10:9091/&screen="+nonce,
		&websocket.DialOptions{Subprotocols: []string{auth.ProtocoleRelais, auth.ProtocoleElevation + elevation}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	readUntil(t, ws, "RFB 003.008\n")
	nav, _ := navOf(t, srv, 2, nonce)
	token := b.screen.sessions()[0].Token
	navUntil(t, nav, "first state", func(m navMessage) bool { return m.State != nil })
	hostile := "x\nFAKE · admin · \x1b[31m<img src=x onerror=alert(1)>"
	b.screen.state(token, screenproto.State{URL: "http://192.168.1.10:9091/", Auth: "http://192.168.1.10:9091", Realm: hostile})
	navUntil(t, nav, "auth asked", func(m navMessage) bool { return m.State != nil && m.State.Auth != "" })
	f := url.Values{"screen": {nonce}, "credential": {"10"}, "origin": {"http://192.168.1.10:9091"}}

	noWeb := &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien", Droits: map[string]bool{droits.IdentifiantsVoir: true}, Sites: []int64{1}}
	srvNo, sNo := b.serverFactor(t, noWeb, "totp")
	sent := len(b.screen.received())
	if code, body := post(t, srvNo, "/devices/2/web/auth", f, b.elevate(t, sNo)); code != http.StatusForbidden {
		t.Errorf("without web.ouvrir: %d %s", code, body)
	}
	if n := len(b.screen.received()); n != sent {
		t.Errorf("%d commands sent", n-sent)
	}
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_credential_http_auth'`); n != 0 {
		t.Errorf("%d journal lines for a refusal", n)
	}
	// The real one, with the hostile realm.
	if code, body := post(t, srv, "/devices/2/web/auth", f, elevation); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var detail string
	if err := b.d.DB.QueryRow(`SELECT detail FROM journal WHERE action = 'journal.web_credential_http_auth'`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if want := `Pare-feu · Clinique Nord · http://192.168.1.10:9091 · "x\nFAKE · admin · \x1b[31m<img src=x onerror=alert(1)>"`; detail != want {
		t.Errorf("journal detail %q, want %q", detail, want)
	}
	// Not taken (the page went elsewhere meanwhile): said.
	b.screen.mu.Lock()
	b.screen.fill = screenproto.FillOrigin
	b.screen.mu.Unlock()
	if code, body := post(t, srv, "/devices/2/web/auth", f, elevation); code != http.StatusOK || !strings.Contains(body, `"fill":"origin"`) {
		t.Fatalf("%d %s", code, body)
	}
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_credential_not_sent' AND detail = 'Pare-feu · Clinique Nord · http://192.168.1.10:9091 · origin'`); n != 1 {
		t.Errorf("%d lines for the credential not taken", n)
	}
	// Everything the tab received, and the log: no password.
	rctx, rcancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer rcancel()
	for {
		_, m, err := nav.Read(rctx)
		if err != nil {
			break
		}
		if strings.Contains(string(m), "Tr0ub4dor") {
			t.Errorf("password in a nav message: %s", m)
		}
	}
	if strings.Contains(logs.String(), "Tr0ub4dor") {
		t.Errorf("password in the log: %s", logs)
	}
}
