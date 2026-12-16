package ecranweb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/screenproto"
	"github.com/Ops-Lorva/relais/internal/screenproxy"
	"github.com/Ops-Lorva/relais/internal/store"
)

// fakeScreen plays relais-screen on a Unix socket: it reads the request,
// answers reason (empty: ready), then sends the RFB banner and echoes.
// With control, it announces the control channel and serves it: the
// first state is the page opened, a navigation becomes the new state, a
// fill answers fill.
type fakeScreen struct {
	ln net.Listener

	mu       sync.Mutex
	reason   string
	control  bool
	// features: those its control channel announces.
	features []string
	fill     string
	requests []screenproto.Request
	conns    []net.Conn
	commands []screenproto.Command
	controls map[string]net.Conn
}

func newFakeScreen(t *testing.T) *fakeScreen {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "screen.sock"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeScreen{ln: ln}
	t.Cleanup(func() { f.close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeScreen) socket() string { return f.ln.Addr().String() }

func (f *fakeScreen) close() {
	f.ln.Close()
	f.mu.Lock()
	for _, c := range f.conns {
		c.Close()
	}
	f.mu.Unlock()
}

func (f *fakeScreen) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	req, err := screenproto.ReadRequest(r)
	if err != nil {
		return
	}
	if req.Control != "" {
		f.serveControl(c, r, req.Control)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.conns = append(f.conns, c)
	reason, control := f.reason, f.control
	f.mu.Unlock()
	if control && reason == "" {
		screenproto.WriteReady(c, screenproto.FeatureControl)
	} else {
		screenproto.WriteResponse(c, reason)
	}
	if reason != "" {
		return
	}
	io.WriteString(c, "RFB 003.008\n")
	io.Copy(c, r)
}

func (f *fakeScreen) serveControl(c net.Conn, r *bufio.Reader, token string) {
	f.mu.Lock()
	var url string
	for _, q := range f.requests {
		if q.Token == token {
			url = q.URL
		}
	}
	if url == "" || !f.control {
		f.mu.Unlock()
		screenproto.WriteResponse(c, screenproto.ReasonInvalid)
		return
	}
	if f.controls == nil {
		f.controls = map[string]net.Conn{}
	}
	f.controls[token] = c
	f.conns = append(f.conns, c)
	features := f.features
	f.mu.Unlock()
	screenproto.WriteReady(c, features...)
	f.state(token, screenproto.State{URL: url})
	for {
		cmd, err := screenproto.ReadCommand(r)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.commands = append(f.commands, cmd)
		fill := f.fill
		f.mu.Unlock()
		switch cmd.Op {
		case screenproto.OpNavigate:
			f.state(token, screenproto.State{URL: cmd.URL, Back: true})
		case screenproto.OpFill, screenproto.OpAuth:
			if fill == "" {
				fill = screenproto.FillDone
			}
			f.mu.Lock()
			screenproto.WriteEvent(c, screenproto.Event{Fill: fill})
			f.mu.Unlock()
		}
	}
}

// state sends a state on the control channel of token's session.
func (f *fakeScreen) state(token string, s screenproto.State) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.controls[token]; c != nil {
		screenproto.WriteEvent(c, screenproto.Event{State: &s})
	}
}

func (f *fakeScreen) received() []screenproto.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]screenproto.Command(nil), f.commands...)
}

func (f *fakeScreen) sessions() []screenproto.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]screenproto.Request(nil), f.requests...)
}

// hubBench: box 1 full (1.5.1), box 2 lite announcing a shell and tcp
// streams, box 3 lite without tcp, box 4 full with an agent older than its
// own web screen (1.1.0) but relaying tcp streams to a device; Bruno admin, Lea technician of the site with
// web.ouvrir only.
type hubBench struct {
	d      *app.Deps
	fa     *apptest.FauxAgents
	screen *fakeScreen
	proxy  *screenproxy.Proxy
	hub    *hubScreen
	mux    *http.ServeMux
	webs   []agentproto.OuvrirFlux
	mu     sync.Mutex
	events chan evenements.Evenement
}

var (
	bruno = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	lea   = &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien", Droits: map[string]bool{droits.WebOuvrir: true}, Sites: []int64{1}}
)

// newHubBench mounts the routes with the hub's engine on a fake
// relais-screen; down: the engine is set but nobody listens.
func newHubBench(t *testing.T, down bool) *hubBench {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@example.test', 'Bruno', 'admin', 1, 'x', 0), (2, 'lea@example.test', 'Lea', 'technicien', 0, 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0)`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, cree_le) VALUES
			(1, 'Relais-01', 1, '1.5.1', 0), (2, 'Serveur-02', 1, '1.5.1', 0), (3, 'Serveur-03', 1, '1.5.1', 0),
			(4, 'Relais-04', 1, '1.0.0', 0)`,
		`UPDATE boitiers SET mode = 'lite' WHERE id IN (2, 3)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &hubBench{d: d, fa: d.Agents.(*apptest.FauxAgents), events: make(chan evenements.Evenement, 16)}
	d.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == evenements.TerminalOuvert {
			b.events <- e
		}
	})
	for id := int64(1); id <= 4; id++ {
		b.fa.Connecter(id)
	}
	b.fa.SetLite(2, agentproto.CapShell, agentproto.CapTCP)
	b.fa.SetLite(3, agentproto.CapShell)
	// The box's engine: a screen that sends its own banner.
	b.fa.Flux = func(id int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		if o.Type != agentproto.TypeWeb {
			return nil, errors.New("unexpected stream")
		}
		b.mu.Lock()
		b.webs = append(b.webs, o)
		b.mu.Unlock()
		return newPipeFlux("RFB box\n"), nil
	}
	socket := filepath.Join(t.TempDir(), "screen.sock")
	if !down {
		b.screen = newFakeScreen(t)
		socket = b.screen.socket()
	}
	proxy := screenproxy.New(d.Agents)
	t.Cleanup(func() { proxy.Close() })
	b.proxy = proxy
	b.mux = http.NewServeMux()
	b.hub = newHubScreen(socket, proxy)
	register(b.mux, d, b.hub)
	return b
}

func (b *hubBench) boxScreens() []agentproto.OuvrirFlux {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]agentproto.OuvrirFlux(nil), b.webs...)
}

func (b *hubBench) get(u *app.Utilisateur, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	b.mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", path, nil), u), "en"))
	return w
}

// server serves the routes as u, behind the authentication middleware with
// a session opened by passkey (exempt from elevation).
func (b *hubBench) server(t *testing.T, u *app.Utilisateur) *httptest.Server {
	t.Helper()
	srv, _ := b.serverFactor(t, u, "passkey")
	return srv
}

// serverFactor is server with a session opened with factor; it also
// returns the session's token.
func (b *hubBench) serverFactor(t *testing.T, u *app.Utilisateur, factor string) (*httptest.Server, string) {
	t.Helper()
	token := fmt.Sprintf("session-%d-%d", u.ID, time.Now().UnixNano())
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', ?)`,
		store.HashJeton(token), u.ID, time.Now().Unix(), time.Now().Add(time.Hour).Unix(), factor); err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = apptest.ConnecterComme(r, u)
		b.mux.ServeHTTP(w, r.WithContext(i18n.AvecLangue(r.Context(), "en")))
	})
	h := auth.Middleware(b.d, inner)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: "relais_session", Value: token})
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, token
}

// open dials the screen of box id on address; the HTTP status when the
// websocket is refused.
func open(t *testing.T, srv *httptest.Server, id int64, address string) (*websocket.Conn, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+fmt.Sprintf("/ws/web?device=%d&url=%s", id, address),
		&websocket.DialOptions{Subprotocols: []string{auth.ProtocoleRelais}})
	if err != nil {
		if res != nil {
			return nil, res.StatusCode
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c, http.StatusSwitchingProtocols
}

// readUntil reads the binary messages until their concatenation contains
// want; the close reason when the screen ends first.
func readUntil(t *testing.T, c *websocket.Conn, want string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got strings.Builder
	for !strings.Contains(got.String(), want) {
		_, b, err := c.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) == codeFin {
				var ce websocket.CloseError
				errors.As(err, &ce)
				return "closed: " + ce.Reason
			}
			t.Fatalf("read: %v (got %q)", err, got.String())
		}
		got.Write(b)
	}
	return ""
}

// closeReason waits for the end of the screen and returns its reason.
func closeReason(t *testing.T, c *websocket.Conn) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			var ce websocket.CloseError
			if !errors.As(err, &ce) {
				t.Fatalf("not closed by the hub: %v", err)
			}
			return ce.Reason
		}
	}
}

func (b *hubBench) opened(t *testing.T) int {
	t.Helper()
	var n int
	if err := b.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.web_opened'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (b *hubBench) event(t *testing.T) evenements.Evenement {
	t.Helper()
	select {
	case e := <-b.events:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("terminal.ouvert not published")
	}
	return evenements.Evenement{}
}

// TestHubScreenPage: with the hub's engine, a lite box announcing tcp
// streams has its Web page; without tcp, or when relais-screen does not
// answer, the 409 of a lite box.
func TestHubScreenPage(t *testing.T) {
	b := newHubBench(t, false)
	if w := b.get(bruno, "/devices/2/web"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-web data-boitier") {
		t.Fatalf("lite box with tcp: %d", w.Code)
	}
	if w := b.get(bruno, "/devices/3/web"); w.Code != http.StatusConflict {
		t.Errorf("lite box without tcp: %d", w.Code)
	}
	// An agent too old for the box's own screen still relays tcp streams.
	if w := b.get(bruno, "/devices/4/web"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-web data-boitier") {
		t.Errorf("old full box: %d", w.Code)
	}
	if w := b.get(bruno, "/devices/1/web"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-web data-boitier") {
		t.Errorf("full box: %d", w.Code)
	}
	if w := b.get(lea, "/devices/2/web"); w.Code != http.StatusOK {
		t.Errorf("technician: %d", w.Code)
	}

	down := newHubBench(t, true)
	if w := down.get(bruno, "/devices/2/web"); w.Code != http.StatusConflict {
		t.Errorf("relais-screen down, lite box: %d", w.Code)
	}
	if w := down.get(bruno, "/devices/1/web"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-web data-boitier") {
		t.Errorf("relais-screen down, full box: %d", w.Code)
	}
	if w := down.get(bruno, "/devices/4/web"); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "data-web data-boitier") {
		t.Errorf("relais-screen down, old full box: %d, screen offered", w.Code)
	}
}

// TestHubScreenLite: the screen of a lite box comes from relais-screen,
// bound to that box; one journal line, one event with engine hub.
func TestHubScreenLite(t *testing.T) {
	b := newHubBench(t, false)
	srv := b.server(t, bruno)
	c, code := open(t, srv, 2, "192.168.1.10:8443")
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("lite box: %d", code)
	}
	if r := readUntil(t, c, "RFB 003.008\n"); r != "" {
		t.Fatalf("lite box: %s", r)
	}
	reqs := b.screen.sessions()
	if len(reqs) != 1 || reqs[0].URL != "http://192.168.1.10:8443/" || !screenproto.ValidToken(reqs[0].Token) {
		t.Fatalf("requests %+v", reqs)
	}
	if e := b.event(t); e.Detail["engine"] != "hub" || e.Detail["type"] != "web" || e.Detail["adresse"] != "192.168.1.10:8443" || *e.BoitierID != 2 {
		t.Errorf("event %+v", e)
	}
	if n := b.opened(t); n != 1 {
		t.Errorf("%d journal lines", n)
	}
	if len(b.boxScreens()) != 0 {
		t.Error("the box was asked for a screen")
	}
}

// TestHubScreenFull: a full box goes through relais-screen too; when
// relais-screen does not answer, through the box as before.
func TestHubScreenFull(t *testing.T) {
	b := newHubBench(t, false)
	c, _ := open(t, b.server(t, bruno), 1, "192.168.1.10")
	if r := readUntil(t, c, "RFB 003.008\n"); r != "" {
		t.Fatal(r)
	}
	if e := b.event(t); e.Detail["engine"] != "hub" {
		t.Errorf("event %+v", e)
	}

	down := newHubBench(t, true)
	c, _ = open(t, down.server(t, bruno), 1, "192.168.1.10")
	if r := readUntil(t, c, "RFB box\n"); r != "" {
		t.Fatal(r)
	}
	if webs := down.boxScreens(); len(webs) != 1 || webs[0].Cible != "http://192.168.1.10/" {
		t.Errorf("box screens %+v", webs)
	}
	if e := down.event(t); e.Detail["engine"] != "box" {
		t.Errorf("event %+v", e)
	}
	if n := down.opened(t); n != 1 {
		t.Errorf("%d journal lines", n)
	}
}

// TestHubScreenLiteRefused: a lite box without the hub's engine, or
// without tcp streams, is refused at the opening, with its reason.
func TestHubScreenLiteRefused(t *testing.T) {
	down := newHubBench(t, true)
	c, _ := open(t, down.server(t, bruno), 2, "192.168.1.10")
	if r := closeReason(t, c); r != i18n.T("en", "web.error.lite") {
		t.Errorf("relais-screen down: %q", r)
	}
	b := newHubBench(t, false)
	c, _ = open(t, b.server(t, bruno), 3, "192.168.1.10")
	if r := closeReason(t, c); r != i18n.T("en", "web.error.lite") {
		t.Errorf("without tcp: %q", r)
	}
	if n := down.opened(t) + b.opened(t); n != 0 {
		t.Errorf("%d journal lines", n)
	}
}

// captureLog returns what the package logs until the end of the test.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return buf
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestOpeningRefusals: a refusal at the opening reaches the tab as the
// close reason of the websocket (the browser cannot read the body of a
// refused handshake), not as "unavailable": an address that is not a
// literal IP, an offline box. Without web.ouvrir, 403 before the
// websocket. Each refusal leaves a log line with the box, the host and
// the reason, and nothing in the audit log.
func TestOpeningRefusals(t *testing.T) {
	logs := captureLog(t)
	b := newHubBench(t, false)
	srv := b.server(t, lea)
	for address, key := range map[string]string{
		"switch.local": "web.error.bad_address", "http://admin:x@10.0.0.1/": "web.error.bad_address",
		"127.0.0.1": "web.error.bad_address", "ftp://10.0.0.1/": "web.error.bad_address",
	} {
		c, code := open(t, srv, 2, url.QueryEscape(address))
		if code != http.StatusSwitchingProtocols {
			t.Fatalf("%s: %d", address, code)
		}
		if r := closeReason(t, c); r != i18n.T("en", key) {
			t.Errorf("%s: %q", address, r)
		}
	}
	b.fa.Deconnecter(1)
	c, _ := open(t, srv, 1, "192.168.1.10")
	if r := closeReason(t, c); r != i18n.T("en", "web.error.offline") {
		t.Errorf("offline: %q", r)
	}
	none := &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien", Droits: map[string]bool{}, Sites: []int64{1}}
	if _, code := open(t, b.server(t, none), 2, "192.168.1.10"); code != http.StatusForbidden {
		t.Errorf("without web.ouvrir: %d", code)
	}
	if n := b.opened(t); n != 0 {
		t.Errorf("%d journal lines", n)
	}
	got := logs.String()
	for _, want := range []string{
		`box 2, "switch.local": opening refused: web.error.bad_address (Lea)`,
		`box 2, "http://admin:x@10.0.0.1/": opening refused: web.error.bad_address (Lea)`,
		`box 1, "http://192.168.1.10/": opening refused: web.error.offline (Lea)`,
		`box 2, "http://192.168.1.10/": opening refused: auth.error.forbidden (Lea)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log without %q:\n%s", want, got)
		}
	}
}

// TestOpeningRefusedByEngine: a refusal of the engine (relais-screen, the
// box) is logged like a refusal of the hub.
func TestOpeningRefusedByEngine(t *testing.T) {
	logs := captureLog(t)
	b := newHubBench(t, false)
	b.screen.reason = screenproto.ReasonInvalid
	c, _ := open(t, b.server(t, lea), 2, "74.95.233.166")
	if r := closeReason(t, c); r != i18n.T("en", "web.end.refused") {
		t.Errorf("reason %q", r)
	}
	if want := `box 2, "http://74.95.233.166/": opening refused: web.end.refused (Lea)`; !strings.Contains(logs.String(), want) {
		t.Errorf("log without %q:\n%s", want, logs.String())
	}
}

// TestHubScreenBoxOffline: the screen ends when its box goes offline.
func TestHubScreenBoxOffline(t *testing.T) {
	defer func(d time.Duration) { onlineEvery = d }(onlineEvery)
	onlineEvery = 20 * time.Millisecond
	b := newHubBench(t, false)
	c, _ := open(t, b.server(t, bruno), 2, "192.168.1.10")
	if r := readUntil(t, c, "RFB 003.008\n"); r != "" {
		t.Fatal(r)
	}
	b.fa.Deconnecter(2)
	if r := closeReason(t, c); r != i18n.T("en", "web.end.lost") {
		t.Errorf("reason %q", r)
	}
}

// TestHubScreenOnePerBox: a second screen on the same box is busy; another
// box is not.
func TestHubScreenOnePerBox(t *testing.T) {
	b := newHubBench(t, false)
	srv := b.server(t, bruno)
	c, _ := open(t, srv, 2, "192.168.1.10")
	if r := readUntil(t, c, "RFB 003.008\n"); r != "" {
		t.Fatal(r)
	}
	second, _ := open(t, srv, 2, "192.168.1.11")
	if r := closeReason(t, second); r != i18n.T("en", "web.end.busy") {
		t.Errorf("second screen: %q", r)
	}
	other, _ := open(t, srv, 1, "192.168.1.11")
	if r := readUntil(t, other, "RFB 003.008\n"); r != "" {
		t.Errorf("other box: %s", r)
	}
	if n := len(b.screen.sessions()); n != 2 {
		t.Errorf("%d sessions", n)
	}
	// Once the first is closed, the box is free again.
	c.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(5 * time.Second)
	for {
		again, _ := open(t, srv, 2, "192.168.1.12")
		r := readUntil(t, again, "RFB 003.008\n")
		if r == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("box still busy: %s", r)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestHubScreenRefusals: relais-screen's refusals end the screen with the
// existing reasons.
func TestHubScreenRefusals(t *testing.T) {
	for reason, key := range map[string]string{
		screenproto.ReasonBusy:        "web.end.unavailable",
		screenproto.ReasonUnavailable: "web.end.unavailable",
		screenproto.ReasonStart:       "web.end.unavailable",
		screenproto.ReasonInvalid:     "web.end.refused",
	} {
		b := newHubBench(t, false)
		b.screen.reason = reason
		c, _ := open(t, b.server(t, bruno), 2, "192.168.1.10")
		if r := closeReason(t, c); r != i18n.T("en", key) {
			t.Errorf("%s: %q", reason, r)
		}
		if n := b.opened(t); n != 0 {
			t.Errorf("%s: %d journal lines", reason, n)
		}
	}
}

// TestHubScreenRights: web.ouvrir is the only right of the Web tab, the
// same with either engine: with it, any literal address, declared or not,
// public included; without it, neither the page nor a screen.
func TestHubScreenRights(t *testing.T) {
	b := newHubBench(t, false)
	srv := b.server(t, lea)
	for _, address := range []string{"192.168.1.99", "http://74.95.233.166/"} {
		c, code := open(t, srv, 2, address)
		if code != http.StatusSwitchingProtocols {
			t.Fatalf("%s: %d", address, code)
		}
		if r := readUntil(t, c, "RFB 003.008\n"); r != "" {
			t.Fatalf("%s: %s", address, r)
		}
		c.Close(websocket.StatusNormalClosure, "")
		b.waitFree(t, 2)
	}
	none := &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien", Droits: map[string]bool{}, Sites: []int64{1}}
	if _, code := open(t, b.server(t, none), 2, "192.168.1.10"); code != http.StatusForbidden {
		t.Errorf("without web.ouvrir: %d", code)
	}
	if w := b.get(none, "/devices/2/web"); w.Code != http.StatusForbidden {
		t.Errorf("page without web.ouvrir: %d", w.Code)
	}
	if n := len(b.screen.sessions()); n != 2 {
		t.Errorf("%d sessions", n)
	}
}

// waitFree waits until box id has no screen of the hub's engine.
func (b *hubBench) waitFree(t *testing.T, id int64) {
	t.Helper()
	h := b.hub
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		busy := h.busy[id]
		h.mu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("box %d still busy", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// pipeFlux is a box stream that sends banner, then echoes.
type pipeFlux struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func newPipeFlux(banner string) *pipeFlux {
	r, w := io.Pipe()
	go w.Write([]byte(banner))
	return &pipeFlux{r: r, w: w}
}

func (p *pipeFlux) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipeFlux) Write(b []byte) (int, error) { return len(b), nil }
func (p *pipeFlux) Close() error                { p.w.Close(); return p.r.Close() }
func (p *pipeFlux) Taille(int, int) error       { return nil }
func (p *pipeFlux) Break() error                { return nil }

// connectThrough asks the proxy, with the token of a screen session, for
// a CONNECT to host; the status of the answer.
func (b *hubBench) connectThrough(t *testing.T, socket, token, host string) int {
	t.Helper()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, screenproto.TokenLine(token))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	rep, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("CONNECT %s: %v", host, err)
	}
	return rep.StatusCode
}

// TestHubScreenNotBound: the browser of a screen opened with web.ouvrir
// alone reaches any literal address through the box, not only the one it
// was opened on: the rights open the tab, not a list of destinations.
func TestHubScreenNotBound(t *testing.T) {
	b := newHubBench(t, false)
	socket := filepath.Join(t.TempDir(), "proxy.sock")
	ln, err := screenproxy.Listen(socket, -1)
	if err != nil {
		t.Fatal(err)
	}
	go b.proxy.Serve(ln)
	b.fa.Flux = func(id int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		return newPipeFlux(""), nil
	}

	c, code := open(t, b.server(t, lea), 2, "192.168.1.10")
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("opening: %d", code)
	}
	if r := readUntil(t, c, "RFB 003.008\n"); r != "" {
		t.Fatal(r)
	}
	token := b.screen.sessions()[0].Token
	for _, host := range []string{"192.168.1.10:8080", "192.168.1.11:443", "74.95.233.166:443"} {
		if got := b.connectThrough(t, socket, token, host); got != http.StatusOK {
			t.Errorf("Lea, %s: %d", host, got)
		}
	}
}
