package ecranweb

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/screenproto"
	"github.com/Ops-Lorva/relais/internal/store"
)

const nonce = "n0nce-of-the-tab-0123456789"

// leaFill is Lea with the reveal's right.
var leaFill = &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien",
	Droits: map[string]bool{droits.WebOuvrir: true, droits.IdentifiantsVoir: true}, Sites: []int64{1}}

// newNavBench is a bench whose relais-screen serves the control channel,
// with credentials on site 1 ("Pare-feu" with a password, "SNMP" without)
// and on site 2.
func newNavBench(t *testing.T) *hubBench {
	t.Helper()
	b := newHubBench(t, false)
	b.screen.control = true
	if _, err := b.d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (2, 'Cabinet Est', 0)`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id   int64
		name string
		site int64
		user string
		pass string
	}{{10, "Pare-feu", 1, "admin", "Tr0ub4dor&3"}, {11, "SNMP", 1, "", ""}, {12, "Est", 2, "root", "est-pass"}} {
		var user, pass any
		if c.user != "" {
			user, _ = b.d.Cles.Sceller([]byte(c.user))
		}
		if c.pass != "" {
			pass, _ = b.d.Cles.Sceller([]byte(c.pass))
		}
		if _, err := b.d.DB.Exec(`INSERT INTO identifiants (id, nom, portee, site_id, utilisateur, mdp, cree_le, modifie_le) VALUES (?, ?, 'site', ?, ?, ?, 0, 0)`,
			c.id, c.name, c.site, user, pass); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// openTab opens the screen of box id on address, as a tab of id tab.
func openTab(t *testing.T, srv *httptest.Server, id int64, address, tab string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+fmt.Sprintf("/ws/web?device=%d&url=%s&screen=%s", id, address, tab),
		&websocket.DialOptions{Subprotocols: []string{auth.ProtocoleRelais}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	if r := readUntil(t, c, "RFB 003.008\n"); r != "" {
		t.Fatal(r)
	}
	return c
}

// navOf dials the navigation channel; the HTTP status when refused.
func navOf(t *testing.T, srv *httptest.Server, id int64, tab string) (*websocket.Conn, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+fmt.Sprintf("/ws/web/nav?device=%d&screen=%s", id, tab), nil)
	if err != nil {
		if res != nil {
			return nil, res.StatusCode
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c, http.StatusSwitchingProtocols
}

// navMessage is what the navigation channel sends.
type navMessage struct {
	State   *screenproto.State `json:"state"`
	Refused bool               `json:"refused"`
}

// navUntil reads the navigation channel until ok; it fails on its end.
func navUntil(t *testing.T, c *websocket.Conn, what string, ok func(navMessage) bool) navMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		var m navMessage
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s: %s", what, b)
		}
		if ok(m) {
			return m
		}
	}
}

func navSend(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func (b *hubBench) waitCommand(t *testing.T, ok func(screenproto.Command) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, c := range b.screen.received() {
			if ok(c) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("command not received: %+v", b.screen.received())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (b *hubBench) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := b.d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestNavAddressBar: the address bar follows the page, scheme included,
// through redirections and the page's own navigations; the buttons go to
// relais-screen; a typed address navigates in the same screen.
func TestNavAddressBar(t *testing.T) {
	b := newNavBench(t)
	srv := b.server(t, bruno)
	openTab(t, srv, 2, "192.168.1.10:8443", nonce)
	nav, code := navOf(t, srv, 2, nonce)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("nav: %d", code)
	}
	navUntil(t, nav, "first state", func(m navMessage) bool { return m.State != nil && m.State.URL == "http://192.168.1.10:8443/" })

	token := b.screen.sessions()[0].Token
	// The device redirects to https, then the page moves by itself.
	b.screen.state(token, screenproto.State{URL: "https://192.168.1.10/login", Back: true, Unverified: true})
	navUntil(t, nav, "redirection", func(m navMessage) bool {
		return m.State != nil && m.State.URL == "https://192.168.1.10/login" && m.State.Unverified && m.State.Back
	})
	b.screen.state(token, screenproto.State{URL: "https://192.168.1.10/#/status", Back: true})
	navUntil(t, nav, "history API", func(m navMessage) bool { return m.State != nil && m.State.URL == "https://192.168.1.10/#/status" })

	for _, op := range []string{"back", "forward", "reload", "stop"} {
		navSend(t, nav, map[string]string{"op": op})
		b.waitCommand(t, func(c screenproto.Command) bool { return c.Op == op })
	}
	navSend(t, nav, map[string]string{"op": "navigate", "url": "192.168.1.11"})
	b.waitCommand(t, func(c screenproto.Command) bool { return c.Op == "navigate" && c.URL == "http://192.168.1.11/" })
	navUntil(t, nav, "navigated", func(m navMessage) bool { return m.State != nil && m.State.URL == "http://192.168.1.11/" })
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_navigated' AND detail = '192.168.1.11' AND boitier_id = 2`); n != 1 {
		t.Errorf("%d navigation journal lines", n)
	}
	// Anything else is refused, never sent.
	before := len(b.screen.received())
	navSend(t, nav, map[string]string{"op": "navigate", "url": "http://example.com/"})
	navUntil(t, nav, "refused address", func(m navMessage) bool { return m.Refused })
	navSend(t, nav, map[string]string{"op": "fill"})
	navSend(t, nav, map[string]string{"op": "reload"})
	b.waitCommand(t, func(c screenproto.Command) bool { return c.Op == "reload" && len(b.screen.received()) == before+1 })
}

// TestNavRefusals: the navigation channel is the tab's that opened the
// screen, of the same account; none for a screen without control.
func TestNavRefusals(t *testing.T) {
	b := newNavBench(t)
	srv := b.server(t, bruno)
	openTab(t, srv, 2, "192.168.1.10", nonce)
	if _, code := navOf(t, srv, 2, "another-tab-0123456789"); code != http.StatusNotFound {
		t.Errorf("another tab: %d", code)
	}
	if _, code := navOf(t, srv, 1, nonce); code != http.StatusNotFound {
		t.Errorf("another box: %d", code)
	}
	if _, code := navOf(t, b.server(t, lea), 2, nonce); code != http.StatusNotFound {
		t.Errorf("another account: %d", code)
	}
	// Without web.ouvrir: 403, whatever the box, seen or not.
	noWeb := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "technicien", Droits: map[string]bool{droits.IdentifiantsVoir: true}, Sites: []int64{1}}
	for _, id := range []int64{2, 99} {
		if _, code := navOf(t, b.server(t, noWeb), id, nonce); code != http.StatusForbidden {
			t.Errorf("without web.ouvrir, box %d: %d", id, code)
		}
	}
	old := newHubBench(t, false)
	osrv := old.server(t, bruno)
	openTab(t, osrv, 2, "192.168.1.10", nonce)
	if _, code := navOf(t, osrv, 2, nonce); code != http.StatusNotFound {
		t.Errorf("relais-screen without control: %d", code)
	}
}

// TestNavAnyAddress: with web.ouvrir alone, a typed address goes to the
// page, declared or not, public included; an address that is not a
// literal IP is refused.
func TestNavAnyAddress(t *testing.T) {
	b := newNavBench(t)
	srv := b.server(t, lea)
	openTab(t, srv, 2, "192.168.1.10", nonce)
	nav, _ := navOf(t, srv, 2, nonce)
	navUntil(t, nav, "first state", func(m navMessage) bool { return m.State != nil })
	for _, address := range []string{"192.168.1.99", "http://74.95.233.166/"} {
		want, _ := agentproto.CibleWeb(address)
		navSend(t, nav, map[string]string{"op": "navigate", "url": address})
		b.waitCommand(t, func(c screenproto.Command) bool { return c.Op == "navigate" && c.URL == want })
	}
	navSend(t, nav, map[string]string{"op": "navigate", "url": "switch.local"})
	navUntil(t, nav, "a name", func(m navMessage) bool { return m.Refused })
}

// fill posts a fill as the server's account, elevation token in its
// header when not empty.
func fill(t *testing.T, srv *httptest.Server, id int64, f url.Values, elevation string) (int, string) {
	t.Helper()
	return post(t, srv, fmt.Sprintf("/devices/%d/web/fill", id), f, elevation)
}

// post posts f to path as the server's account, elevation token in its
// header when not empty.
func post(t *testing.T, srv *httptest.Server, path string, f url.Values, elevation string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if elevation != "" {
		req.Header.Set("X-Relais-Elevation", elevation)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

// elevate returns an elevation token of session.
func (b *hubBench) elevate(t *testing.T, session string) string {
	t.Helper()
	token := "elevation-" + session
	if _, err := b.d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(token), store.HashJeton(session), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return token
}

// TestFill: the reveal's right and elevation type a credential of the
// box's site into the page of the screen, on the origin shown; the
// password only goes to relais-screen; one journal line without it; an
// address that would carry it is masked.
func TestFill(t *testing.T) {
	b := newNavBench(t)
	srv, session := b.serverFactor(t, leaFill, "totp")
	elevation := b.elevate(t, session)
	// The screen is opened under elevation too.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port) VALUES (2, 'ssh', '192.168.1.10', 22)`); err != nil {
		t.Fatal(err)
	}
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/web?device=2&url=192.168.1.10&screen="+nonce,
		&websocket.DialOptions{Subprotocols: []string{auth.ProtocoleRelais, auth.ProtocoleElevation + elevation}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	readUntil(t, ws, "RFB 003.008\n")
	nav, _ := navOf(t, srv, 2, nonce)
	token := b.screen.sessions()[0].Token
	b.screen.state(token, screenproto.State{URL: "https://192.168.1.10/login?next=%2F"})
	navUntil(t, nav, "login page", func(m navMessage) bool { return m.State != nil && strings.HasPrefix(m.State.URL, "https://") })

	ok := url.Values{"screen": {nonce}, "credential": {"10"}, "origin": {"https://192.168.1.10"}}
	if code, body := fill(t, srv, 2, ok, ""); code != http.StatusForbidden || !strings.Contains(body, "elevation") {
		t.Fatalf("without elevation: %d %s", code, body)
	}
	code, body := fill(t, srv, 2, ok, elevation)
	if code != http.StatusOK || !strings.Contains(body, `"fill":"done"`) || strings.Contains(body, "Tr0ub4dor") {
		t.Fatalf("fill: %d %s", code, body)
	}
	b.waitCommand(t, func(c screenproto.Command) bool {
		return c.Op == "fill" && c.Origin == "https://192.168.1.10" && c.User == "admin" && c.Password == "Tr0ub4dor&3"
	})
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_credential_filled' AND boitier_id = 2 AND acteur_id = 2
		AND detail = 'Pare-feu · Clinique Nord · https://192.168.1.10'`); n != 1 {
		t.Errorf("%d fill journal lines", n)
	}
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE instr(detail, 'Tr0ub4dor') > 0`); n != 0 {
		t.Error("password in the journal")
	}
	// A device that puts the password in its address: masked in the bar.
	b.screen.state(token, screenproto.State{URL: "https://192.168.1.10/cgi?user=admin&pwd=Tr0ub4dor%263"})
	m := navUntil(t, nav, "masked", func(m navMessage) bool { return m.State != nil && strings.Contains(m.State.URL, "cgi") })
	if strings.Contains(m.State.URL, "Tr0ub4dor") || !strings.Contains(m.State.URL, "user=admin") {
		t.Errorf("address %q", m.State.URL)
	}
	// A form whose hidden field brings the password over MaxURL: no piece
	// of it in the bar.
	b.screen.state(token, screenproto.State{URL: "https://192.168.1.10/echo?hidden=" + strings.Repeat("a", 1990) + "&username=admin&password=Tr0ub4dor%263"})
	m = navUntil(t, nav, "long form", func(m navMessage) bool { return m.State != nil && strings.Contains(m.State.URL, "echo") })
	if strings.Contains(m.State.URL, "password=T") || strings.Contains(m.State.URL, "Tr0") || len(m.State.URL) > screenproto.MaxURL {
		t.Errorf("long form: …%s", m.State.URL[max(0, len(m.State.URL)-60):])
	}

	sent := len(b.screen.received())
	for what, c := range map[string]struct {
		f    url.Values
		code int
	}{
		"another origin": {url.Values{"screen": {nonce}, "credential": {"10"}, "origin": {"https://192.168.1.11"}}, http.StatusConflict},
		"another site":   {url.Values{"screen": {nonce}, "credential": {"12"}, "origin": {"https://192.168.1.10"}}, http.StatusNotFound},
		"no password":    {url.Values{"screen": {nonce}, "credential": {"11"}, "origin": {"https://192.168.1.10"}}, http.StatusNotFound},
		"another tab":    {url.Values{"screen": {"another-tab-0123456789"}, "credential": {"10"}, "origin": {"https://192.168.1.10"}}, http.StatusConflict},
		"bad credential": {url.Values{"screen": {nonce}, "credential": {"x"}, "origin": {"https://192.168.1.10"}}, http.StatusBadRequest},
	} {
		if code, body := fill(t, srv, 2, c.f, elevation); code != c.code {
			t.Errorf("%s: %d %s", what, code, body)
		}
	}
	if n := len(b.screen.received()); n != sent {
		t.Errorf("%d commands sent by refused fills", n-sent)
	}

	// Without the reveal's right, or without web.ouvrir: nothing.
	srvLea, sLea := b.serverFactor(t, lea, "totp")
	if code, _ := fill(t, srvLea, 2, ok, b.elevate(t, sLea)); code != http.StatusForbidden {
		t.Errorf("without identifiants.voir: %d", code)
	}
	only := &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien", Droits: map[string]bool{droits.IdentifiantsVoir: true}, Sites: []int64{1}}
	srvOnly, sOnly := b.serverFactor(t, only, "totp")
	if code, _ := fill(t, srvOnly, 2, ok, b.elevate(t, sOnly)); code != http.StatusForbidden {
		t.Errorf("without web.ouvrir: %d", code)
	}
	// A box of a site the account does not see: 404 before anything.
	other := &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien", Droits: leaFill.Droits, Sites: []int64{2}}
	srvOther, sOther := b.serverFactor(t, other, "totp")
	if code, _ := fill(t, srvOther, 2, ok, b.elevate(t, sOther)); code != http.StatusNotFound {
		t.Errorf("unseen box: %d", code)
	}
}

// TestHTTPAuth: the page asks for an HTTP authentication: the tab sees its
// origin and realm; the reveal's right and elevation send a credential of
// the box's site to relais-screen for that origin only, journaled without
// its values; none goes for a page that asks nothing, or for another
// origin.
func TestHTTPAuth(t *testing.T) {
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
	ok := url.Values{"screen": {nonce}, "credential": {"10"}, "origin": {"http://192.168.1.10:9091"}}
	path := "/devices/2/web/auth"
	if code, body := post(t, srv, path, ok, elevation); code != http.StatusConflict || !strings.Contains(body, `"fill":"origin"`) {
		t.Fatalf("nothing asked: %d %s", code, body)
	}

	b.screen.state(token, screenproto.State{URL: "http://192.168.1.10:9091/transmission/web/", Auth: "http://192.168.1.10:9091", Realm: "Transmission"})
	m := navUntil(t, nav, "auth asked", func(m navMessage) bool { return m.State != nil && m.State.Auth != "" })
	if m.State.Auth != "http://192.168.1.10:9091" || m.State.Realm != "Transmission" {
		t.Fatalf("state %+v", m.State)
	}
	if code, body := post(t, srv, path, ok, ""); code != http.StatusForbidden || !strings.Contains(body, "elevation") {
		t.Fatalf("without elevation: %d %s", code, body)
	}
	sent := len(b.screen.received())
	for what, c := range map[string]struct {
		f    url.Values
		code int
	}{
		"another origin": {url.Values{"screen": {nonce}, "credential": {"10"}, "origin": {"http://192.168.1.10"}}, http.StatusConflict},
		"another site":   {url.Values{"screen": {nonce}, "credential": {"12"}, "origin": {"http://192.168.1.10:9091"}}, http.StatusNotFound},
		"another tab":    {url.Values{"screen": {"another-tab-0123456789"}, "credential": {"10"}, "origin": {"http://192.168.1.10:9091"}}, http.StatusConflict},
	} {
		if code, body := post(t, srv, path, c.f, elevation); code != c.code {
			t.Errorf("%s: %d %s", what, code, body)
		}
	}
	if n := len(b.screen.received()); n != sent {
		t.Errorf("%d commands sent by refused answers", n-sent)
	}
	code, body := post(t, srv, path, ok, elevation)
	if code != http.StatusOK || !strings.Contains(body, `"fill":"done"`) || strings.Contains(body, "Tr0ub4dor") {
		t.Fatalf("auth: %d %s", code, body)
	}
	b.waitCommand(t, func(c screenproto.Command) bool {
		return c.Op == screenproto.OpAuth && c.Origin == "http://192.168.1.10:9091" && c.User == "admin" && c.Password == "Tr0ub4dor&3"
	})
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_credential_http_auth' AND boitier_id = 2 AND acteur_id = 2
		AND detail = 'Pare-feu · Clinique Nord · http://192.168.1.10:9091 · "Transmission"'`); n != 1 {
		t.Errorf("%d journal lines", n)
	}
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE instr(detail, 'Tr0ub4dor') > 0`); n != 0 {
		t.Error("password in the journal")
	}
	srvLea, sLea := b.serverFactor(t, lea, "totp")
	if code, _ := post(t, srvLea, path, ok, b.elevate(t, sLea)); code != http.StatusForbidden {
		t.Errorf("without identifiants.voir: %d", code)
	}
	other := &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien", Droits: leaFill.Droits, Sites: []int64{2}}
	srvOther, sOther := b.serverFactor(t, other, "totp")
	if code, _ := post(t, srvOther, path, ok, b.elevate(t, sOther)); code != http.StatusNotFound {
		t.Errorf("unseen box: %d", code)
	}
}

// TestFillAfterMove: once the box is on another site, the screen is gone
// and nothing is typed.
func TestFillAfterMove(t *testing.T) {
	b := newNavBench(t)
	srv := b.server(t, bruno)
	ws := openTab(t, srv, 2, "192.168.1.10", nonce)
	nav, _ := navOf(t, srv, 2, nonce)
	navUntil(t, nav, "first state", func(m navMessage) bool { return m.State != nil })
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	// Before the event arrives: the site of the screen is checked.
	if code, _ := fill(t, srv, 2, url.Values{"screen": {nonce}, "credential": {"10"}, "origin": {"http://192.168.1.10"}}, ""); code != http.StatusConflict {
		t.Errorf("fill after the move: %d", code)
	}
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierDeplace, Quand: time.Now(), BoitierID: ptr(int64(2)),
		ActeurID: ptr(int64(1)), Acteur: "Bruno", Detail: map[string]string{"nom": "Serveur-02", "site": "Cabinet Est"}})
	if r := closeReason(t, ws); r != i18n.T("en", "web.end.moved") {
		t.Errorf("reason %q", r)
	}
	if n := b.count(t, `SELECT COUNT(*) FROM journal WHERE action = 'journal.web_closed_moved' AND boitier_id = 2 AND detail = 'Bruno'`); n != 1 {
		t.Errorf("%d closing journal lines", n)
	}
	for _, c := range b.screen.received() {
		if c.Op == screenproto.OpFill {
			t.Errorf("filled %+v", c.Origin)
		}
	}
}

// TestMoveClosesEveryScreenOfTheBox: a move ends the screens of the box,
// whoever opened them, whatever the engine; not those of other boxes.
func TestMoveClosesEveryScreenOfTheBox(t *testing.T) {
	b := newHubBench(t, true)
	c, _ := open(t, b.server(t, bruno), 1, "192.168.1.10")
	if r := readUntil(t, c, "RFB box\n"); r != "" {
		t.Fatal(r)
	}
	b2 := newHubBench(t, false)
	other := openTab(t, b2.server(t, bruno), 2, "192.168.1.10", "")
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierDeplace, Quand: time.Now(), BoitierID: ptr(int64(1))})
	if r := closeReason(t, c); r != i18n.T("en", "web.end.moved") {
		t.Errorf("box engine: %q", r)
	}
	b2.d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierDeplace, Quand: time.Now(), BoitierID: ptr(int64(3))})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := other.Read(ctx); websocket.CloseStatus(err) != -1 {
		t.Errorf("screen of another box closed: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

// TestPageBrowser: the tab offers the site's bookmarks, the addresses of
// its device sheets, and, to whoever may reveal them, the names of its
// credentials with a password, those of the device's addresses known;
// never a value. Adding and removing bookmarks: to whoever documents the
// site.
func TestPageBrowser(t *testing.T) {
	b := newNavBench(t)
	for _, q := range []string{
		`INSERT INTO site_web_bookmarks (id, site_id, name, url, created_at) VALUES (1, 1, 'Enregistreur', 'https://192.168.1.50/', 0), (2, 2, 'Est', 'http://10.2.0.1/', 0)`,
		`INSERT INTO site_equipements (site_id, nom, type, adresse, identifiant_id, cree_le, modifie_le) VALUES (1, 'Pare-feu', 'pare-feu', '192.168.1.1', 10, 0, 0)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	page := b.get(bruno, "/devices/2/web").Body.String()
	for _, want := range []string{`data-site="1"`, `https://192.168.1.50/`, `Enregistreur`, `http://192.168.1.1/`,
		`data-credential="10"`, `data-hosts="192.168.1.1"`, `Pare-feu`, `data-bookmark-add`, `data-bookmark-remove="1"`,
		`data-action="avant"`, `data-unverified`} {
		if !strings.Contains(page, want) {
			t.Errorf("page without %s", want)
		}
	}
	for _, not := range []string{`10.2.0.1`, `data-credential="11"`, `data-credential="12"`, `Tr0ub4dor`, "admin"} {
		if strings.Contains(page, not) {
			t.Errorf("page with %s", not)
		}
	}
	// A declared connection carrying the credential: its host too, its
	// port being the console's.
	if _, err := b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, credential_id) VALUES (2, 'ssh', '192.168.1.2', 22, 10),
		(2, 'ssh', '192.168.1.3', 22, NULL)`); err != nil {
		t.Fatal(err)
	}
	page = b.get(bruno, "/devices/2/web").Body.String()
	for _, want := range []string{`data-hosts="192.168.1.1 192.168.1.2"`, `data-credentials-all hidden>All<`} {
		if !strings.Contains(page, want) {
			t.Errorf("page without %s", want)
		}
	}
	page = b.get(lea, "/devices/2/web").Body.String()
	if !strings.Contains(page, "Enregistreur") || strings.Contains(page, "data-credential") || strings.Contains(page, "data-bookmark-add") {
		t.Error("Lea: bookmarks to read only, no credential")
	}
	page = b.get(leaFill, "/devices/2/web").Body.String()
	if !strings.Contains(page, `data-credential="10"`) || !strings.Contains(page, `data-auth-myself hidden>Type it myself<`) {
		t.Error("Lea with identifiants.voir: no credential, or no entry to type it")
	}
}

// TestNavOriginOfRealAddress: the origin a fill is checked against comes
// from the address of the page, never from the masked one shown.
func TestNavOriginOfRealAddress(t *testing.T) {
	n := &navigation{subs: map[chan struct{}]struct{}{}, long: true, masks: []string{"192.168.1.10"}}
	n.update(screenproto.State{URL: "https://192.168.1.10/x"})
	if s, _ := n.current(); strings.Contains(s.URL, "192.168.1.10") {
		t.Errorf("shown %s", s.URL)
	}
	if o := n.origin(); o != "https://192.168.1.10" {
		t.Errorf("origin %q", o)
	}
}

// TestNavMaskLimit: past maxMasks passwords, a new one is refused rather
// than an old one forgotten.
func TestNavMaskLimit(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	n := &navigation{conn: a, subs: map[chan struct{}]struct{}{}, fills: make(chan string, 1), done: make(chan struct{})}
	for i := range maxMasks {
		n.masks = append(n.masks, fmt.Sprint("secret-", i))
	}
	if n.canMask("another") || !n.canMask("secret-0") {
		t.Fatal("canMask")
	}
	res, err := n.fill(context.Background(), screenproto.OpFill, "https://192.168.1.10", "admin", "another")
	if err != nil || res != fillLimit || len(n.masks) != maxMasks || n.masks[0] != "secret-0" {
		t.Errorf("%q %v %d", res, err, len(n.masks))
	}
}
