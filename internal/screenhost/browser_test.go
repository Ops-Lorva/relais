package screenhost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// fakeChrome plays the DevTools pipe of a browser with one tab, T1, whose
// history it keeps.
type fakeChrome struct {
	in  *bufio.Reader
	out *os.File

	mu        sync.Mutex
	history   []string
	cur       int
	methods   []string
	evaluated []string
	contexts  []float64
	closed    []string
	fill      string
	// protocol, status: the scheme ("https:" when empty) and the HTTP
	// status the page reports; params: the parameters of each method
	// called, in order.
	protocol string
	status   float64
	params   map[string][]map[string]any
	wmu      sync.Mutex
}

// dup returns a copy of f's descriptor: the session closes its own copy
// of the browser's ends once the browser is started.
func dup(t interface{ Fatal(...any) }, f *os.File) *os.File {
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return os.NewFile(uintptr(fd), f.Name())
}

func newFakeChrome(in, out *os.File, url string) *fakeChrome {
	f := &fakeChrome{in: bufio.NewReader(in), out: out, history: []string{url}, fill: screenproto.FillDone}
	go f.run()
	return f
}

func (f *fakeChrome) send(v any) {
	b, _ := json.Marshal(v)
	f.wmu.Lock()
	f.out.Write(append(b, 0))
	f.wmu.Unlock()
}

func (f *fakeChrome) event(method string, params any) {
	f.send(map[string]any{"method": method, "sessionId": "S1", "params": params})
}

func (f *fakeChrome) navigated() {
	f.event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "T1", "url": "x"}})
}

func (f *fakeChrome) run() {
	defer f.out.Close()
	for {
		b, err := f.in.ReadBytes(0)
		if err != nil {
			return
		}
		var m struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		json.Unmarshal(b[:len(b)-1], &m)
		f.mu.Lock()
		f.methods = append(f.methods, m.Method)
		if f.params == nil {
			f.params = map[string][]map[string]any{}
		}
		f.params[m.Method] = append(f.params[m.Method], m.Params)
		var result any = map[string]any{}
		after := func() {}
		switch m.Method {
		case "Target.setDiscoverTargets":
			url := f.history[0]
			after = func() {
				f.send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]any{"targetId": "T1", "type": "page", "url": url}}})
			}
		case "Target.attachToTarget":
			result = map[string]any{"sessionId": "S1"}
		case "Page.getNavigationHistory":
			var e []map[string]any
			for i, u := range f.history {
				e = append(e, map[string]any{"id": i + 1, "url": u})
			}
			result = map[string]any{"currentIndex": f.cur, "entries": e}
		case "Page.navigate":
			f.history = append(f.history[:f.cur+1], m.Params["url"].(string))
			f.cur++
			after = f.navigated
		case "Page.navigateToHistoryEntry":
			f.cur = int(m.Params["entryId"].(float64)) - 1
			after = f.navigated
		case "Page.createIsolatedWorld":
			result = map[string]any{"executionContextId": 5}
		case "Runtime.evaluate":
			if strings.Contains(m.Params["expression"].(string), "responseStatus") {
				p := f.protocol
				if p == "" {
					p = "https:"
				}
				result = map[string]any{"result": map[string]any{"type": "string", "value": fmt.Sprint(p, " ", f.status)}}
				break
			}
			f.evaluated = append(f.evaluated, m.Params["expression"].(string))
			f.contexts = append(f.contexts, m.Params["contextId"].(float64))
			result = map[string]any{"result": map[string]any{"type": "string", "value": f.fill}}
		case "Target.closeTarget":
			f.closed = append(f.closed, m.Params["targetId"].(string))
		}
		f.mu.Unlock()
		f.send(map[string]any{"id": m.ID, "result": result})
		after()
	}
}

// pushState: the page changes its address itself (history API).
func (f *fakeChrome) pushState(url string) {
	f.mu.Lock()
	f.history = append(f.history[:f.cur+1], url)
	f.cur++
	f.mu.Unlock()
	f.event("Page.navigatedWithinDocument", map[string]any{"frameId": "T1", "url": url})
}

// called returns the parameters of the calls of method.
func (f *fakeChrome) called(method string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.params[method])
}

func (f *fakeChrome) snapshot() (methods, evaluated, closed []string, contexts []float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.methods), slices.Clone(f.evaluated), slices.Clone(f.closed), slices.Clone(f.contexts)
}

// openScreen opens a screen on url; its token, its features and the
// connection.
func (f *hostFixture) openScreen(url string) (string, []string, net.Conn) {
	f.t.Helper()
	tok, _ := screenproto.NewToken()
	c, err := net.Dial("unix", f.socket)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	screenproto.WriteRequest(c, screenproto.Request{URL: url, Token: tok})
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	features, err := screenproto.ReadReady(bufio.NewReader(c))
	if err != nil {
		f.t.Fatal(err)
	}
	c.SetReadDeadline(time.Time{})
	return tok, features, c
}

// control opens the control channel of the session of token.
func (f *hostFixture) control(token string) (net.Conn, *bufio.Reader, error) {
	c, r, _, err := f.controlLong(token, false)
	return c, r, err
}

// controlLong opens the control channel, asking for long addresses or
// not; the features announced.
func (f *hostFixture) controlLong(token string, long bool) (net.Conn, *bufio.Reader, []string, error) {
	f.t.Helper()
	c, err := net.Dial("unix", f.socket)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	screenproto.WriteRequest(c, screenproto.Request{Control: token, LongURL: long})
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	features, err := screenproto.ReadReady(r)
	return c, r, features, err
}

// TestControlLongURL: a hub that asks gets the address up to MaxLongURL,
// Cut beyond; another gets MaxURL at most, Cut beyond.
func TestControlLongURL(t *testing.T) {
	for _, long := range []bool{true, false} {
		f := newHostFixture(t, nil)
		tok, _, _ := f.openScreen("https://10.0.0.1/")
		chrome := f.exec.chrome(t)
		_, r, features, err := f.controlLong(tok, long)
		if err != nil || !slices.Contains(features, screenproto.FeatureLongURL) {
			t.Fatalf("%v %v", features, err)
		}
		stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
		limit := screenproto.MaxURL
		if long {
			limit = screenproto.MaxLongURL
		}
		for _, n := range []int{3000, 10000} {
			u := "https://10.0.0.1/?" + strings.Repeat("a", n)
			chrome.mu.Lock()
			chrome.history = append(chrome.history, u)
			chrome.cur = len(chrome.history) - 1
			chrome.mu.Unlock()
			chrome.navigated()
			s := stateUntil(t, r, "long page", func(s screenproto.State) bool { return strings.HasPrefix(s.URL, "https://10.0.0.1/?a") })
			want, cut := u, false
			if len(u) > limit {
				want, cut = u[:limit], true
			}
			if s.URL != want || s.Cut != cut {
				t.Errorf("long %v, %d bytes: %d bytes, cut %v", long, len(u), len(s.URL), s.Cut)
			}
			chrome.mu.Lock()
			chrome.history = chrome.history[:1]
			chrome.cur = 0
			chrome.mu.Unlock()
			chrome.navigated()
			stateUntil(t, r, "back", func(s screenproto.State) bool { return s.URL == "https://10.0.0.1/" })
		}
	}
}

// stateUntil reads the events until a state satisfies ok.
func stateUntil(t *testing.T, r *bufio.Reader, what string, ok func(screenproto.State) bool) screenproto.State {
	t.Helper()
	for {
		e, err := screenproto.ReadEvent(r)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if e.State != nil && ok(*e.State) {
			return *e.State
		}
	}
}

func (f *fakeExec) chrome(t *testing.T) *fakeChrome {
	t.Helper()
	var c *fakeChrome
	eventually(t, "no browser", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.chromes) > 0 {
			c = f.chromes[len(f.chromes)-1]
		}
		return c != nil
	})
	return c
}

// TestControlFollowsPage: relais-screen announces the control channel; the
// state follows navigations, the history API and the certificate; the
// commands go to the page in front.
func TestControlFollowsPage(t *testing.T) {
	f := newHostFixture(t, nil)
	tok, features, _ := f.openScreen("https://10.0.0.1/")
	if !slices.Equal(features, []string{screenproto.FeatureControl}) {
		t.Fatalf("features %v", features)
	}
	started, _, _ := f.exec.snapshot()
	b := started[len(started)-1]
	if !slices.Contains(b.Args, "--remote-debugging-pipe") || len(b.ExtraFiles) != 2 {
		t.Fatalf("browser without its pipe: %v", b.Args)
	}
	// Never a password offered to be saved: the profile says so before the
	// browser starts.
	dir := filepath.Join(f.cfg.WorkDir, fmt.Sprint(os.Getuid()))
	prefs, err := os.ReadFile(filepath.Join(dir, "profile", "Default", "Preferences"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Credentials *bool `json:"credentials_enable_service"`
		Profile     struct {
			PasswordManager *bool `json:"password_manager_enabled"`
		} `json:"profile"`
	}
	if json.Unmarshal(prefs, &p) != nil || p.Credentials == nil || *p.Credentials || p.Profile.PasswordManager == nil || *p.Profile.PasswordManager {
		t.Errorf("preferences %s", prefs)
	}

	chrome := f.exec.chrome(t)
	c, r, err := f.control(tok)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL == "https://10.0.0.1/" && !s.Back })

	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpNavigate, URL: "http://10.0.0.2/login"})
	stateUntil(t, r, "after navigate", func(s screenproto.State) bool { return s.URL == "http://10.0.0.2/login" && s.Back && !s.Forward })

	chrome.pushState("http://10.0.0.2/#/status")
	stateUntil(t, r, "after pushState", func(s screenproto.State) bool { return s.URL == "http://10.0.0.2/#/status" && s.Back })

	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpBack})
	stateUntil(t, r, "after back", func(s screenproto.State) bool { return s.URL == "http://10.0.0.2/login" && s.Forward })
	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpForward})
	stateUntil(t, r, "after forward", func(s screenproto.State) bool { return s.URL == "http://10.0.0.2/#/status" && !s.Forward })

	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpNavigate, URL: "https://10.0.0.3/"})
	stateUntil(t, r, "https", func(s screenproto.State) bool { return s.URL == "https://10.0.0.3/" })
	chrome.event("Security.visibleSecurityStateChanged", map[string]any{"visibleSecurityState": map[string]any{
		"securityState": "insecure-broken", "certificateSecurityState": map[string]any{"certificateNetworkError": "net::ERR_CERT_AUTHORITY_INVALID"}}})
	stateUntil(t, r, "unverified", func(s screenproto.State) bool { return s.Unverified })
	chrome.event("Page.frameStartedLoading", map[string]any{"frameId": "T1"})
	stateUntil(t, r, "loading", func(s screenproto.State) bool { return s.Loading })
	chrome.event("Page.frameStoppedLoading", map[string]any{"frameId": "T1"})
	stateUntil(t, r, "loaded", func(s screenproto.State) bool { return !s.Loading })

	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpReload})
	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpStop})
	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpFill, Origin: "https://10.0.0.3", User: "admin", Password: "s3cret\"'"})
	for {
		e, err := screenproto.ReadEvent(r)
		if err != nil {
			t.Fatal(err)
		}
		if e.Fill != "" {
			if e.Fill != screenproto.FillDone {
				t.Fatalf("fill %q", e.Fill)
			}
			break
		}
	}
	methods, evaluated, _, contexts := chrome.snapshot()
	for _, m := range []string{"Page.enable", "Security.enable", "Page.reload", "Page.stopLoading", "Page.createIsolatedWorld"} {
		if !slices.Contains(methods, m) {
			t.Errorf("%s not called: %v", m, methods)
		}
	}
	// The values go as data, in a world of their own.
	if len(evaluated) != 1 || !strings.HasSuffix(evaluated[0], `)(...["https://10.0.0.3","admin","s3cret\"'"])`) || contexts[0] != 5 {
		t.Errorf("evaluated %q in %v", evaluated, contexts)
	}

	// A developer tools window is closed at once.
	chrome.send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]any{"targetId": "D1", "type": "page", "url": "devtools://devtools/bundled/devtools_app.html"}}})
	eventually(t, "developer tools left open", func() bool {
		_, _, closed, _ := chrome.snapshot()
		return slices.Contains(closed, "D1")
	})
	// So are the browser's own pages a shortcut opens (Ctrl+T, Ctrl+N,
	// Ctrl+H…), at once or once the page turns into one; a page a page
	// opened stays.
	chrome.send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]any{"targetId": "N1", "type": "page", "url": "chrome://new-tab-page/"}}})
	chrome.send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]any{"targetId": "N2", "type": "page", "url": "about:blank"}}})
	chrome.send(map[string]any{"method": "Target.targetInfoChanged", "params": map[string]any{"targetInfo": map[string]any{"targetId": "N2", "type": "page", "url": "chrome://history/"}}})
	chrome.send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]any{"targetId": "P1", "type": "page", "url": "https://10.0.0.3/popup", "openerId": "T1"}}})
	eventually(t, "browser pages left open", func() bool {
		_, _, closed, _ := chrome.snapshot()
		return slices.Contains(closed, "N1") && slices.Contains(closed, "N2")
	})
	time.Sleep(50 * time.Millisecond)
	if _, _, closed, _ := chrome.snapshot(); slices.Contains(closed, "P1") {
		t.Error("a page's popup closed")
	}
}

// TestControlFillResults: the page's answer comes back as is, anything
// else as no field.
func TestControlFillResults(t *testing.T) {
	f := newHostFixture(t, nil)
	tok, _, _ := f.openScreen("https://10.0.0.1/")
	chrome := f.exec.chrome(t)
	c, r, err := f.control(tok)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
	for give, want := range map[string]string{screenproto.FillOrigin: screenproto.FillOrigin, "weird": screenproto.FillNoField} {
		chrome.mu.Lock()
		chrome.fill = give
		chrome.mu.Unlock()
		screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpFill, Origin: "https://10.0.0.1", Password: "x"})
		for {
			e, err := screenproto.ReadEvent(r)
			if err != nil {
				t.Fatal(err)
			}
			if e.Fill != "" {
				if e.Fill != want {
					t.Errorf("%s: %s", give, e.Fill)
				}
				break
			}
		}
	}
}

// TestControlRefusals: an unknown token gets no channel; a refused command
// ends the channel; the channel ends with its session.
func TestControlRefusals(t *testing.T) {
	f := newHostFixture(t, nil)
	other, _ := screenproto.NewToken()
	if _, _, err := f.control(other); err == nil || err.Error() != screenproto.ReasonInvalid {
		t.Fatalf("unknown token: %v", err)
	}
	tok, _, screen := f.openScreen("http://10.0.0.1/")
	f.exec.chrome(t)
	c, r, err := f.control(tok)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
	io.WriteString(c, `{"op":"navigate","url":"http://example.com/"}`+"\n")
	if _, err := io.ReadAll(r); err != nil {
		t.Fatalf("channel kept after a refused command: %v", err)
	}

	c, r, err = f.control(tok)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stateUntil(t, r, "state again", func(s screenproto.State) bool { return s.URL != "" })
	screen.Close()
	if _, err := io.ReadAll(r); err != nil {
		t.Fatalf("channel survived its session: %v", err)
	}
	if _, _, err := f.control(tok); err == nil {
		t.Fatal("control of an ended session")
	}
}

// withAuthTimes shortens authWait and authHold for a test.
func withAuthTimes(t *testing.T, wait, hold time.Duration) {
	w, h := authWait, authHold
	authWait, authHold = wait, hold
	t.Cleanup(func() { authWait, authHold = w, h })
}

// TestControlHTTPAuth: relais-screen pauses the documents and calls, to see
// the HTTP authentications they meet. A server's challenge stays paused,
// the page's state naming its origin and realm: the credential the hub
// sends for that origin answers it (the request goes on: no navigation, a
// form's POST stays one); past authWait it is left to the browser's own
// sign-in box. A proxy's challenge never waits nor gets a credential, and
// ends what the page asked before.
func TestControlHTTPAuth(t *testing.T) {
	withAuthTimes(t, 300*time.Millisecond, time.Hour)
	f := newHostFixture(t, nil)
	tok, _, _ := f.openScreen("http://10.0.0.2:9091/")
	chrome := f.exec.chrome(t)
	c, r, features, err := f.controlLong(tok, true)
	if err != nil || !slices.Contains(features, screenproto.FeatureAuth) {
		t.Fatalf("%v %v", features, err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
	enable := chrome.called("Fetch.enable")
	if len(enable) != 1 || enable[0]["handleAuthRequests"] != true || fmt.Sprint(enable[0]["patterns"]) != "[map[resourceType:Document urlPattern:*] map[resourceType:XHR urlPattern:*] map[resourceType:Fetch urlPattern:*]]" {
		t.Fatalf("Fetch.enable %v", enable)
	}
	chrome.event("Fetch.requestPaused", map[string]any{"requestId": "R1", "resourceType": "Document", "request": map[string]any{"url": "http://10.0.0.2:9091/"}})
	eventually(t, "document left paused", func() bool {
		l := chrome.called("Fetch.continueRequest")
		return len(l) == 1 && l[0]["requestId"] == "R1"
	})

	answered := func() map[string]string {
		got := map[string]string{}
		for _, a := range chrome.called("Fetch.continueWithAuth") {
			got[fmt.Sprint(a["requestId"])] = fmt.Sprint(a["authChallengeResponse"])
		}
		return got
	}
	answer := func(id string) string {
		t.Helper()
		var a string
		eventually(t, id+" left unanswered", func() bool { a = answered()[id]; return a != "" })
		return a
	}
	challenge := func(id, source, origin string) {
		chrome.event("Fetch.authRequired", map[string]any{"requestId": id, "frameId": "T1", "resourceType": "Document",
			"request":       map[string]any{"url": "http://10.0.0.2:9091/transmission/web/"},
			"authChallenge": map[string]any{"source": source, "origin": origin, "scheme": "basic", "realm": "Transmission"}})
	}
	var last screenproto.State // the last state read with a result
	result := func() string {
		t.Helper()
		for {
			e, err := screenproto.ReadEvent(r)
			if err != nil {
				t.Fatal(err)
			}
			if e.State != nil {
				last = *e.State
			}
			if e.Fill != "" {
				return e.Fill
			}
		}
	}
	const provided = "map[password:secret response:ProvideCredentials username:admin]"
	auth := func(origin string) string {
		t.Helper()
		screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpAuth, Origin: origin, User: "admin", Password: "secret"})
		return result()
	}

	challenge("P1", "Proxy", "http://10.0.0.2:9091")
	if a := answer("P1"); a != "map[response:Default]" {
		t.Fatalf("proxy challenge: %v", a)
	}
	reads := len(chrome.called("Page.getNavigationHistory"))
	challenge("A1", "Server", "http://10.0.0.2:9091")
	stateUntil(t, r, "auth asked", func(s screenproto.State) bool { return s.Auth == "http://10.0.0.2:9091" && s.Realm == "Transmission" })
	// The history is read again: no other event comes while it waits.
	eventually(t, "history not read", func() bool { return len(chrome.called("Page.getNavigationHistory")) > reads })
	if got := auth("http://10.0.0.3"); got != screenproto.FillOrigin {
		t.Fatalf("other origin: %s", got)
	}
	if got := auth("http://10.0.0.2:9091"); got != screenproto.FillDone {
		t.Fatalf("auth: %s", got)
	}
	if a := answer("A1"); a != provided {
		t.Fatalf("paused challenge: %s", a)
	}
	if last.Auth != "" {
		stateUntil(t, r, "answered", func(s screenproto.State) bool { return s.Auth == "" })
	}
	if l := chrome.called("Page.navigate"); len(l) != 0 {
		t.Fatalf("page asked again: %v", l)
	}
	// A refused credential: asked again, paused again.
	challenge("A2", "Server", "http://10.0.0.2:9091")
	stateUntil(t, r, "asked again", func(s screenproto.State) bool { return s.Auth != "" })
	// The proxy's challenge of the page ends it: the browser's box.
	challenge("A3", "Proxy", "http://10.0.0.2:9091")
	stateUntil(t, r, "after the proxy", func(s screenproto.State) bool { return s.Auth == "" })
	if a, b := answer("A2"), answer("A3"); a != "map[response:Default]" || b != "map[response:Default]" {
		t.Fatalf("A2 %s, A3 %s", a, b)
	}

	// Past authWait: the browser's box; the same challenge again (its
	// box cancelled, a credential typed there refused) is left to it.
	challenge("A4", "Server", "http://10.0.0.2:9091")
	stateUntil(t, r, "asked", func(s screenproto.State) bool { return s.Auth != "" })
	if a := answer("A4"); a != "map[response:Default]" {
		t.Fatalf("A4 %s", a)
	}
	challenge("A5", "Server", "http://10.0.0.2:9091")
	if a := answer("A5"); a != "map[response:Default]" {
		t.Fatalf("A5 %s", a)
	}
	// The credential then asks the page again, in place, and answers its
	// next challenge of that origin, once; never another origin's.
	if got := auth("http://10.0.0.2:9091"); got != screenproto.FillDone {
		t.Fatalf("auth: %s", got)
	}
	_, evaluated, _, _ := chrome.snapshot()
	if len(evaluated) != 1 || evaluated[0] != `location.replace("http://10.0.0.2:9091/transmission/web/")` {
		t.Fatalf("asked again by %q", evaluated)
	}
	if l := chrome.called("Page.navigate"); len(l) != 0 {
		t.Fatalf("navigated: %v", l)
	}
	challenge("A6", "Server", "http://10.0.0.9")
	challenge("A7", "Server", "http://10.0.0.2:9091")
	if a := answer("A6"); a != "map[response:Default]" {
		t.Fatalf("A6: %s", a)
	}
	if a := answer("A7"); a != provided {
		t.Fatalf("A7: %s", a)
	}
	challenge("A8", "Server", "http://10.0.0.2:9091")
	stateUntil(t, r, "asked after the credential", func(s screenproto.State) bool { return s.Auth != "" })
	time.Sleep(100 * time.Millisecond)
	if a := answered()["A8"]; a != "" {
		t.Fatalf("credential used twice: %s", a)
	}

	// The sign-in box over an error page: still asked.
	chrome.mu.Lock()
	chrome.protocol, chrome.status = "chrome-error:", 401
	chrome.mu.Unlock()
	chrome.event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "T1", "url": "chrome-error://chromewebdata/", "unreachableUrl": "http://10.0.0.2:9091/transmission/web/"}})
	time.Sleep(100 * time.Millisecond)
	chrome.mu.Lock()
	chrome.protocol, chrome.status = "http:", 200
	chrome.mu.Unlock()
	chrome.event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "T1", "url": "http://10.0.0.2:9091/transmission/web/"}})
	s := stateUntil(t, r, "auth forgotten", func(s screenproto.State) bool { return s.Auth == "" })
	if s.Realm != "" {
		t.Errorf("realm kept: %+v", s)
	}
	challenge("A9", "Server", "http://10.0.0.2:9091")
	stateUntil(t, r, "auth asked again", func(s screenproto.State) bool { return s.Auth != "" })
	chrome.event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "T1", "url": "http://10.0.0.5/"}})
	stateUntil(t, r, "other origin", func(s screenproto.State) bool { return s.Auth == "" })
	// Stopped: the paused challenge is over.
	challenge("A10", "Server", "http://10.0.0.2:9091")
	stateUntil(t, r, "asked", func(s screenproto.State) bool { return s.Auth != "" })
	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpStop})
	stateUntil(t, r, "stopped", func(s screenproto.State) bool { return s.Auth == "" })
}

// TestControlHTTPAuthHeld: the credential kept for a challenge left to
// the browser is dropped after authHold, used or not.
func TestControlHTTPAuthHeld(t *testing.T) {
	withAuthTimes(t, 10*time.Millisecond, 200*time.Millisecond)
	f := newHostFixture(t, nil)
	tok, _, _ := f.openScreen("http://10.0.0.2:9091/")
	chrome := f.exec.chrome(t)
	_, r, _, err := f.controlLong(tok, true)
	if err != nil {
		t.Fatal(err)
	}
	stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
	chrome.event("Fetch.authRequired", map[string]any{"requestId": "A1", "frameId": "T1", "resourceType": "Document",
		"request":       map[string]any{"url": "http://10.0.0.2:9091/"},
		"authChallenge": map[string]any{"source": "Server", "origin": "http://10.0.0.2:9091", "realm": "R"}})
	eventually(t, "left to the browser", func() bool { return len(chrome.called("Fetch.continueWithAuth")) == 1 })
	f.host.mu.Lock()
	b := f.host.live[tok].browser
	f.host.mu.Unlock()
	if got := b.apply(screenproto.Command{Op: screenproto.OpAuth, Origin: "http://10.0.0.2:9091", User: "admin", Password: "secret"}); got != screenproto.FillDone {
		t.Fatal(got)
	}
	pg := b.front()
	held := func() bool { b.mu.Lock(); defer b.mu.Unlock(); return pg.answer != nil }
	if !held() {
		t.Fatal("credential not kept")
	}
	eventually(t, "credential kept past authHold", func() bool { return !held() })
}

// TestControlHTTPAuthCalls: the challenges of the scripts' calls of the
// page's origin (a camera's API) are the page's: paused together, all
// answered by the credential, which then answers each later call of its
// origin once; a call it answered asked again (refused) ends it. Another
// origin's call is left to the browser.
func TestControlHTTPAuthCalls(t *testing.T) {
	withAuthTimes(t, time.Hour, time.Hour)
	f := newHostFixture(t, nil)
	tok, _, _ := f.openScreen("http://10.0.0.2:9091/")
	chrome := f.exec.chrome(t)
	c, r, _, err := f.controlLong(tok, true)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
	enable := chrome.called("Fetch.enable")
	if len(enable) != 1 || fmt.Sprint(enable[0]["patterns"]) != "[map[resourceType:Document urlPattern:*] map[resourceType:XHR urlPattern:*] map[resourceType:Fetch urlPattern:*]]" {
		t.Fatalf("Fetch.enable %v", enable)
	}
	chrome.event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "T1", "url": "http://10.0.0.2:9091/camera/index.html"}})
	answered := func() map[string]string {
		got := map[string]string{}
		for _, a := range chrome.called("Fetch.continueWithAuth") {
			got[fmt.Sprint(a["requestId"])] = fmt.Sprint(a["authChallengeResponse"])
		}
		return got
	}
	answer := func(id string) string {
		t.Helper()
		var a string
		eventually(t, id+" left unanswered", func() bool { a = answered()[id]; return a != "" })
		return a
	}
	call := func(id, origin string) {
		chrome.event("Fetch.authRequired", map[string]any{"requestId": id, "frameId": "T1", "resourceType": "XHR",
			"request":       map[string]any{"url": origin + "/axis-cgi/param.cgi"},
			"authChallenge": map[string]any{"source": "Server", "origin": origin, "scheme": "digest", "realm": "AXIS"}})
	}
	call("X0", "http://10.0.0.9")
	if a := answer("X0"); a != "map[response:Default]" {
		t.Fatalf("other origin's call: %s", a)
	}
	call("X1", "http://10.0.0.2:9091")
	stateUntil(t, r, "auth asked", func(s screenproto.State) bool { return s.Auth == "http://10.0.0.2:9091" && s.Realm == "AXIS" })
	call("X2", "http://10.0.0.2:9091")
	time.Sleep(100 * time.Millisecond)
	if a := answered(); a["X1"] != "" || a["X2"] != "" {
		t.Fatalf("not paused: %v", a)
	}
	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpAuth, Origin: "http://10.0.0.2:9091", User: "root", Password: "secret"})
	const provided = "map[password:secret response:ProvideCredentials username:root]"
	if a, b := answer("X1"), answer("X2"); a != provided || b != provided {
		t.Fatalf("X1 %s, X2 %s", a, b)
	}
	// The page is not asked again: its calls went on.
	_, evaluated, _, _ := chrome.snapshot()
	if len(evaluated) != 0 || len(chrome.called("Page.reload")) != 0 {
		t.Fatalf("asked again: %v", evaluated)
	}
	call("X3", "http://10.0.0.2:9091")
	if a := answer("X3"); a != provided {
		t.Fatalf("later call: %s", a)
	}
	// X3 refused: asked again, paused, the credential forgotten.
	call("X3", "http://10.0.0.2:9091")
	stateUntil(t, r, "asked again", func(s screenproto.State) bool { return s.Auth != "" })
	call("X4", "http://10.0.0.2:9091")
	time.Sleep(100 * time.Millisecond)
	if a := answered()["X4"]; a != "" {
		t.Fatalf("refused credential sent again: %s", a)
	}
}

// TestControlHTTPAuthBeforeFollowed: the first page may meet its
// authentication before relais-screen follows it (the browser's sign-in
// box over an error page, or the refusal's page): it is asked again once,
// in place, so that the challenge is seen; a page that loaded, or met a
// network error (its request may have acted), is not.
func TestControlHTTPAuthBeforeFollowed(t *testing.T) {
	for _, c := range []struct {
		protocol string
		status   float64
		reload   bool
	}{{"chrome-error:", 401, true}, {"http:", 401, true}, {"http:", 200, false}, {"chrome-error:", 0, false}} {
		f := newHostFixture(t, nil)
		tok, _, _ := f.openScreen("http://10.0.0.2:9091/")
		chrome := f.exec.chrome(t)
		chrome.mu.Lock()
		chrome.protocol, chrome.status = c.protocol, c.status
		chrome.mu.Unlock()
		_, r, _, err := f.controlLong(tok, true)
		if err != nil {
			t.Fatal(err)
		}
		stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
		eventually(t, "status not read", func() bool { return len(chrome.called("Runtime.evaluate")) >= 1 })
		time.Sleep(50 * time.Millisecond)
		_, evaluated, _, _ := chrome.snapshot()
		if got := slices.Equal(evaluated, []string{`location.replace("http://10.0.0.2:9091/")`}); got != c.reload {
			t.Errorf("%s %v: asked again %v (%q)", c.protocol, c.status, got, evaluated)
		}
		if l := chrome.called("Page.navigate"); len(l) != 0 {
			t.Errorf("navigated: %v", l)
		}
	}
	// Still blank when followed: the first page it commits decides.
	f := newHostFixture(t, nil)
	tok, _, _ := f.openScreen("http://10.0.0.2:9091/")
	chrome := f.exec.chrome(t)
	chrome.mu.Lock()
	chrome.protocol = "about:"
	chrome.mu.Unlock()
	f.controlLong(tok, true)
	eventually(t, "status not read", func() bool { return len(chrome.called("Runtime.evaluate")) == 1 })
	chrome.mu.Lock()
	chrome.protocol, chrome.status = "chrome-error:", 401
	chrome.mu.Unlock()
	chrome.event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "T1", "url": "chrome-error://chromewebdata/", "unreachableUrl": "http://10.0.0.2:9091/"}})
	eventually(t, "not asked again", func() bool {
		_, evaluated, _, _ := chrome.snapshot()
		return slices.Equal(evaluated, []string{`location.replace("http://10.0.0.2:9091/")`})
	})
	chrome.event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "T1", "url": "chrome-error://chromewebdata/", "unreachableUrl": "http://10.0.0.2:9091/"}})
	time.Sleep(50 * time.Millisecond)
	if _, evaluated, _, _ := chrome.snapshot(); len(evaluated) != 1 {
		t.Errorf("asked again %d times, want 1", len(evaluated))
	}
}

// TestControlHTTPAuthRelease: OpRelease gives the paused challenge of its
// origin to the browser's box at once, not another origin's; the state
// still names it.
func TestControlHTTPAuthRelease(t *testing.T) {
	withAuthTimes(t, time.Hour, time.Hour)
	f := newHostFixture(t, nil)
	tok, _, _ := f.openScreen("http://10.0.0.2:9091/")
	chrome := f.exec.chrome(t)
	c, r, features, err := f.controlLong(tok, true)
	if err != nil || !slices.Contains(features, screenproto.FeatureAuthRelease) {
		t.Fatalf("%v %v", features, err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stateUntil(t, r, "first state", func(s screenproto.State) bool { return s.URL != "" })
	chrome.event("Fetch.authRequired", map[string]any{"requestId": "A1", "frameId": "T1", "resourceType": "Document",
		"request":       map[string]any{"url": "http://10.0.0.2:9091/"},
		"authChallenge": map[string]any{"source": "Server", "origin": "http://10.0.0.2:9091", "realm": "R"}})
	stateUntil(t, r, "asked", func(s screenproto.State) bool { return s.Auth == "http://10.0.0.2:9091" })
	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpRelease, Origin: "http://10.0.0.9"})
	time.Sleep(100 * time.Millisecond)
	if l := chrome.called("Fetch.continueWithAuth"); len(l) != 0 {
		t.Fatalf("another origin released it: %v", l)
	}
	screenproto.WriteCommand(c, screenproto.Command{Op: screenproto.OpRelease, Origin: "http://10.0.0.2:9091"})
	eventually(t, "not released", func() bool {
		l := chrome.called("Fetch.continueWithAuth")
		return len(l) == 1 && l[0]["requestId"] == "A1" && fmt.Sprint(l[0]["authChallengeResponse"]) == "map[response:Default]"
	})
	f.host.mu.Lock()
	b := f.host.live[tok].browser
	f.host.mu.Unlock()
	if s := b.state(); s.Auth != "http://10.0.0.2:9091" {
		t.Errorf("state %+v", s)
	}
}
