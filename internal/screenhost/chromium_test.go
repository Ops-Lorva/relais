package screenhost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// The HTTP authentication against a real Chromium (RELAIS_CHROMIUM: its
// path; these tests are skipped without) and local servers. Headless,
// unless RELAIS_CHROMIUM_DISPLAY names an X display: then in a kiosk
// window as relais-screen runs it, which TestChromiumHeadful needs.

const chromiumPassword = "hunter2-test"

// startChromium starts a Chromium at first, driven as relais-screen does,
// and follows it. Its profile goes with the test, once all its processes
// are gone.
func startChromium(t *testing.T, first string, flags ...string) *browser {
	t.Helper()
	path := os.Getenv("RELAIS_CHROMIUM")
	if path == "" {
		t.Skip("RELAIS_CHROMIUM not set")
	}
	profile := t.TempDir()
	toR, toW, _ := os.Pipe()
	fromR, fromW, _ := os.Pipe()
	mode := "--headless=new"
	display := os.Getenv("RELAIS_CHROMIUM_DISPLAY")
	if display != "" {
		mode = "--kiosk"
	}
	args := append([]string{mode, "--remote-debugging-pipe", "--user-data-dir=" + profile,
		"--no-first-run", "--disable-gpu", "--disable-dev-shm-usage", "--ignore-certificate-errors"}, flags...)
	cmd := exec.Command(path, append(args, first)...)
	cmd.ExtraFiles = []*os.File{toR, fromW}
	// A group of its own: its helpers outlive a kill of the browser alone.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if display != "" {
		cmd.Env = append(os.Environ(), "DISPLAY="+display)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	toR.Close()
	fromW.Close()
	b := newBrowser(newCDP(toW, fromR))
	t.Cleanup(func() {
		b.close()
		group := -cmd.Process.Pid
		syscall.Kill(group, syscall.SIGKILL)
		cmd.Wait()
		for limit := time.Now().Add(20 * time.Second); !errors.Is(syscall.Kill(group, 0), syscall.ESRCH); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(limit) {
				t.Error("browser processes still there")
				return
			}
			syscall.Kill(group, syscall.SIGKILL)
		}
	})
	if first == "about:blank" {
		chromiumUntil(t, b, "no page", func(s screenproto.State) bool { return s.URL == "about:blank" })
		// Fetch is enabled right after the page is followed.
		time.Sleep(time.Second)
	}
	return b
}

func chromiumUntil(t *testing.T, b *browser, what string, ok func(screenproto.State) bool) {
	t.Helper()
	for limit := time.Now().Add(90 * time.Second); !ok(b.state()); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatalf("%s: %+v", what, b.state())
		}
	}
}

// evaluate returns expr's value in the page in front, from its own world.
func evaluate(t *testing.T, b *browser, expr string) string {
	t.Helper()
	pg := b.front()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var r struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := b.c.call(ctx, pg.session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &r); err != nil {
		t.Fatal(err)
	}
	return r.Result.Value
}

func chromiumHistory(t *testing.T, b *browser) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var h history
	if err := b.c.call(ctx, b.front().session, "Page.getNavigationHistory", nil, &h); err != nil {
		t.Fatal(err)
	}
	var l []string
	for i, e := range h.Entries {
		m := ""
		if i == h.CurrentIndex {
			m = "*"
		}
		l = append(l, m+e.URL)
	}
	return l
}

func open(b *browser, address string) {
	b.apply(screenproto.Command{Op: screenproto.OpNavigate, URL: address})
}

func signIn(b *browser, origin, password string) string {
	return b.apply(screenproto.Command{Op: screenproto.OpAuth, Origin: origin, User: "admin", Password: password})
}

// seen records what a server received.
type seen struct {
	mu   sync.Mutex
	reqs []string
	auth int // requests with a credential (Authorization, Proxy-Authorization)
}

func (s *seen) add(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := r.Header.Get("Authorization") + r.Header.Get("Proxy-Authorization")
	if a != "" {
		s.auth++
	}
	s.reqs = append(s.reqs, fmt.Sprintf("%s %s%s auth=%t", r.Method, r.Host, r.URL.Path, a != ""))
}

func (s *seen) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs), s.auth
}

func (s *seen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.reqs, " | ")
}

var digestField = regexp.MustCompile(`(\w+)=(?:"([^"]*)"|([^,\s]+))`)

func digestGood(r *http.Request, realm, nonce string) bool {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Digest ") {
		return false
	}
	f := map[string]string{}
	for _, m := range digestField.FindAllStringSubmatch(h[7:], -1) {
		f[m[1]] = m[2] + m[3]
	}
	sum := func(s string) string { x := md5.Sum([]byte(s)); return hex.EncodeToString(x[:]) }
	ha1 := sum("admin:" + realm + ":" + chromiumPassword)
	ha2 := sum(r.Method + ":" + f["uri"])
	return f["username"] == "admin" && f["nonce"] == nonce && f["response"] == sum(ha1+":"+nonce+":"+f["nc"]+":"+f["cnonce"]+":"+f["qop"]+":"+ha2)
}

// good: the request carries the right Basic or Digest credential.
func good(r *http.Request, scheme, realm string) bool {
	if scheme == "digest" {
		return digestGood(r, realm, "n0nce")
	}
	u, p, ok := r.BasicAuth()
	return ok && u == "admin" && p == chromiumPassword
}

func challengeOf(w http.ResponseWriter, scheme, realm string) {
	if scheme == "digest" {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm=%q, qop="auth", nonce="n0nce", opaque="o"`, realm))
	} else {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Basic realm=%q`, realm))
	}
	w.WriteHeader(http.StatusUnauthorized)
	w.Write([]byte("<h1>refused</h1>"))
}

// authServer asks for scheme, then answers with ok (a welcome page when
// nil).
func authServer(t *testing.T, rec *seen, scheme, realm string, ok func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if good(r, scheme, realm) {
			if ok != nil {
				ok(w, r)
				return
			}
			fmt.Fprintf(w, "<h1>welcome %s</h1>", r.Method)
			return
		}
		challengeOf(w, scheme, realm)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// captureLog returns what the log receives during the test.
func captureLog(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	var mu sync.Mutex
	old := log.Writer()
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// TestChromiumHTTPAuth: a server that asks for Basic authentication,
// opened after relais-screen follows the page or at the browser's start
// (the challenge met before): the page's state names the challenge, the
// credential sent for its origin opens the page, the server sees it.
func TestChromiumHTTPAuth(t *testing.T) {
	for _, start := range []bool{false, true} {
		t.Run(map[bool]string{false: "navigated", true: "at start"}[start], func(t *testing.T) {
			var authorized atomic.Int32
			srv := authServer(t, &seen{}, "basic", "Transmission", func(w http.ResponseWriter, r *http.Request) {
				authorized.Add(1)
				w.Write([]byte("<h1>welcome</h1>"))
			})
			address := srv.URL + "/transmission/web/"
			first := "about:blank"
			if start {
				first = address
			}
			b := startChromium(t, first)
			if !start {
				open(b, address)
			}
			chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
			if s := b.state(); s.Realm != "Transmission" || authorized.Load() != 0 {
				t.Fatalf("%+v, %d", s, authorized.Load())
			}
			if got := signIn(b, "http://192.0.2.1", chromiumPassword); got != screenproto.FillOrigin {
				t.Fatalf("other origin: %s", got)
			}
			if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
				t.Fatalf("auth: %s", got)
			}
			chromiumUntil(t, b, "page opened", func(s screenproto.State) bool { return s.Auth == "" && s.URL == address && !s.Loading })
			if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "welcome") || authorized.Load() == 0 {
				t.Fatalf("page %q, authorized %d", v, authorized.Load())
			}
			if h := chromiumHistory(t, b); slices.Index(h, "*"+address) != len(h)-1 || slices.Contains(h, address) {
				t.Errorf("history %v", h)
			}
		})
	}
}

// TestChromiumAuthRelease: released (no credential to offer, or "Type it
// myself"), the paused challenge goes to the browser at once: in
// headless, its refusal within 2 s; the state still names it, and a
// credential sent then still opens the page.
func TestChromiumAuthRelease(t *testing.T) {
	withAuthTimes(t, time.Hour, 30*time.Second)
	rec := &seen{}
	srv := authServer(t, rec, "basic", "R", nil)
	b := startChromium(t, "about:blank")
	open(b, srv.URL+"/r/")
	chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL && s.Loading })
	start := time.Now()
	b.apply(screenproto.Command{Op: screenproto.OpRelease, Origin: srv.URL})
	chromiumUntil(t, b, "left to the browser", func(s screenproto.State) bool { return !s.Loading })
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("browser's box after %v", d)
	}
	if s := b.state(); s.Auth != srv.URL {
		t.Fatalf("state %+v", s)
	}
	if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
		t.Fatal(got)
	}
	chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading })
	time.Sleep(time.Second)
	if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "welcome") {
		t.Fatalf("body %q, %s", v, rec)
	}
	if h := chromiumHistory(t, b); len(h) != 2 {
		t.Errorf("history %v", h)
	}
}

// TestChromiumAuthSchemes: Basic and Digest; the challenge waits without
// a loop; a wrong credential is asked again once; the right one opens.
func TestChromiumAuthSchemes(t *testing.T) {
	logs := captureLog(t)
	for _, scheme := range []string{"basic", "digest"} {
		t.Run(scheme, func(t *testing.T) {
			rec := &seen{}
			srv := authServer(t, rec, scheme, "Zone", nil)
			b := startChromium(t, "about:blank")
			open(b, srv.URL+"/a/")
			chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
			if s := b.state(); s.Realm != "Zone" {
				t.Fatalf("realm %q", s.Realm)
			}
			n0, _ := rec.counts()
			time.Sleep(2 * time.Second)
			if n1, _ := rec.counts(); n1 != n0 || b.state().Auth != srv.URL {
				t.Fatalf("waiting: %d -> %d requests, %+v", n0, n1, b.state())
			}
			if got := signIn(b, srv.URL, "wrong"); got != screenproto.FillDone {
				t.Fatalf("wrong: %q", got)
			}
			chromiumUntil(t, b, "asked again", func(s screenproto.State) bool { return s.Auth == srv.URL })
			n2, _ := rec.counts()
			time.Sleep(2 * time.Second)
			if n3, _ := rec.counts(); n3 != n2 || n2-n0 > 2 {
				t.Fatalf("wrong credential: %d, %d, %d requests: %s", n0, n2, n3, rec)
			}
			if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
				t.Fatalf("right: %q", got)
			}
			chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && s.URL == srv.URL+"/a/" && !s.Loading })
			if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "welcome") {
				t.Fatalf("body %q, %s", v, rec)
			}
		})
	}
	if strings.Contains(logs.String(), chromiumPassword) || strings.Contains(logs.String(), "wrong") {
		t.Errorf("log: %s", logs)
	}
}

// TestChromiumAuthLeftToBrowser: past authWait the challenge is the
// browser's; the credential then asks the page again in place: no entry
// added to the history.
func TestChromiumAuthLeftToBrowser(t *testing.T) {
	withAuthTimes(t, 2*time.Second, 30*time.Second)
	rec := &seen{}
	srv := authServer(t, rec, "basic", "H", nil)
	b := startChromium(t, "about:blank")
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<h1>plain</h1>")) }))
	defer plain.Close()
	open(b, plain.URL+"/plain")
	chromiumUntil(t, b, "plain", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/plain") && !s.Loading })
	open(b, srv.URL+"/h/")
	chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
	chromiumUntil(t, b, "left to the browser", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/h/") && !s.Loading })
	if s := b.state(); s.Auth != srv.URL {
		t.Fatalf("forgotten: %+v", s)
	}
	if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
		t.Fatal(got)
	}
	chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading })
	time.Sleep(time.Second)
	if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "welcome") {
		t.Fatalf("body %q, %s", v, rec)
	}
	if h := chromiumHistory(t, b); len(h) != 3 || h[2] != "*"+srv.URL+"/h/" {
		t.Errorf("history %v", h)
	}
}

// crossServer: a server of another origin that asks for Basic and says
// when a credential reached it.
func crossServer(t *testing.T, tls bool) (*httptest.Server, *seen) {
	rec := &seen{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if _, _, ok := r.BasicAuth(); ok {
			w.Write([]byte("<h1>LEAKED</h1>"))
			return
		}
		challengeOf(w, "basic", "Other")
	})
	var srv *httptest.Server
	if tls {
		srv = httptest.NewTLSServer(h)
	} else {
		srv = httptest.NewServer(h)
	}
	t.Cleanup(srv.Close)
	return srv, rec
}

// TestChromiumAuthLeaks: the credential goes to the origin confirmed
// only: not to a redirection's target, to frames of other origins, other
// ports, https, nor to the proxy; a frame's challenge is answered for its
// origin alone, then the page's state comes back.
func TestChromiumAuthLeaks(t *testing.T) {
	logs := captureLog(t)
	asOther := func(srv *httptest.Server) string { return strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) }

	t.Run("redirect to another origin", func(t *testing.T) {
		other, orec := crossServer(t, false)
		a := authServer(t, &seen{}, "basic", "A", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, asOther(other)+"/p", http.StatusFound)
		})
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/r")
		chromiumUntil(t, b, "challenge A", func(s screenproto.State) bool { return s.Auth == a.URL })
		signIn(b, a.URL, chromiumPassword)
		chromiumUntil(t, b, "challenge B", func(s screenproto.State) bool { return s.Auth == asOther(other) })
		time.Sleep(2 * time.Second)
		if _, n := orec.counts(); n != 0 {
			t.Fatalf("leak to the redirection's target: %s", orec)
		}
	})

	t.Run("frames of other origins", func(t *testing.T) {
		var srvs []*httptest.Server
		var recs []*seen
		for _, tls := range []bool{false, false, true} {
			s, r := crossServer(t, tls)
			srvs, recs = append(srvs, s), append(recs, r)
		}
		a := authServer(t, &seen{}, "basic", "A", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `<h1>A</h1><iframe src="%s/i"></iframe><iframe src="%s/i"></iframe><iframe src="%s/i"></iframe><img src="%s/img">`,
				asOther(srvs[0]), srvs[1].URL, srvs[2].URL, asOther(srvs[0]))
		})
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/f")
		chromiumUntil(t, b, "challenge A", func(s screenproto.State) bool { return s.Auth == a.URL })
		signIn(b, a.URL, chromiumPassword)
		time.Sleep(5 * time.Second)
		for i, r := range recs {
			if _, n := r.counts(); n != 0 {
				t.Fatalf("leak to frame %d: %s", i, r)
			}
		}
	})

	// A frame of the same site (another port: in the page's process);
	// another site's is a target of its own, left to the browser.
	t.Run("frame of another origin answered", func(t *testing.T) {
		frec := &seen{}
		frame := authServer(t, frec, "basic", "F", nil)
		prec := &seen{}
		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			prec.add(r)
			fmt.Fprintf(w, `<h1>page</h1><iframe src="%s/i"></iframe>`, frame.URL)
		}))
		defer page.Close()
		b := startChromium(t, "about:blank")
		open(b, page.URL+"/p")
		chromiumUntil(t, b, "frame's challenge", func(s screenproto.State) bool { return s.Auth == frame.URL && s.URL == page.URL+"/p" })
		if got := signIn(b, frame.URL, chromiumPassword); got != screenproto.FillDone {
			t.Fatal(got)
		}
		chromiumUntil(t, b, "state back", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading })
		time.Sleep(time.Second)
		if _, n := frec.counts(); n != 1 {
			t.Errorf("frame: %s", frec)
		}
		if _, n := prec.counts(); n != 0 {
			t.Errorf("page: %s", prec)
		}
		if s := b.state(); s.URL != page.URL+"/p" {
			t.Errorf("page left: %+v", s)
		}
	})

	t.Run("proxy challenge", func(t *testing.T) {
		prec := &seen{}
		px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			prec.add(r)
			if strings.HasPrefix(r.Host, "a.test") {
				if u, p, ok := r.BasicAuth(); ok && u == "admin" && p == chromiumPassword {
					http.Redirect(w, r, "http://p.test/x", http.StatusFound)
					return
				}
				challengeOf(w, "basic", "A")
				return
			}
			if r.Header.Get("Proxy-Authorization") != "" {
				w.Write([]byte("<h1>PROXY LEAKED</h1>"))
				return
			}
			w.Header().Set("Proxy-Authenticate", `Basic realm="px"`)
			w.WriteHeader(http.StatusProxyAuthRequired)
		}))
		defer px.Close()
		b := startChromium(t, "about:blank", "--proxy-server="+px.URL, "--proxy-bypass-list=<-loopback>")
		open(b, "http://a.test/r")
		chromiumUntil(t, b, "challenge A", func(s screenproto.State) bool { return s.Auth == "http://a.test" })
		signIn(b, "http://a.test", chromiumPassword)
		time.Sleep(5 * time.Second)
		prec.mu.Lock()
		reqs := slices.Clone(prec.reqs)
		prec.mu.Unlock()
		for _, r := range reqs {
			if strings.HasPrefix(r, "GET p.test") && strings.HasSuffix(r, "auth=true") {
				t.Fatalf("leak to the proxy: %s", prec)
			}
		}
		if s := b.state(); s.Auth != "" {
			t.Errorf("state after the proxy's challenge: %+v", s)
		}
	})

	t.Run("kept, then dropped", func(t *testing.T) {
		withAuthTimes(t, time.Second, 3*time.Second)
		var challenge atomic.Bool
		challenge.Store(true)
		rec := &seen{}
		a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.add(r)
			if good(r, "basic", "") {
				w.Write([]byte("<h1>welcome</h1>"))
				return
			}
			if r.URL.Path == "/x" && !challenge.Load() {
				w.Write([]byte("<h1>open</h1>"))
				return
			}
			challengeOf(w, "basic", r.URL.Query().Get("realm"))
		}))
		defer a.Close()
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/x?realm=R1")
		chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == a.URL })
		chromiumUntil(t, b, "left to the browser", func(s screenproto.State) bool { return !s.Loading })
		challenge.Store(false)
		// Asked again, not challenged: the credential waits, authHold.
		signIn(b, a.URL, chromiumPassword)
		chromiumUntil(t, b, "open", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading })
		pg := b.front()
		kept := func() bool { b.mu.Lock(); defer b.mu.Unlock(); return pg.answer != nil }
		if !kept() {
			t.Fatal("credential not kept")
		}
		time.Sleep(4 * time.Second)
		if kept() {
			t.Fatal("credential kept past authHold")
		}
		_, before := rec.counts()
		open(b, a.URL+"/y/?realm=R2")
		chromiumUntil(t, b, "challenge after authHold", func(s screenproto.State) bool { return s.Auth == a.URL && s.Realm == "R2" })
		time.Sleep(500 * time.Millisecond)
		if _, after := rec.counts(); after != before {
			t.Fatalf("credential used after authHold: %s", rec)
		}
	})
	if strings.Contains(logs.String(), chromiumPassword) {
		t.Errorf("password in the log: %s", logs)
	}
}

// TestChromiumAuthRealm: the server's realm travels as text: hostile,
// long, control characters, invalid UTF-8; the event the hub reads stays
// valid.
func TestChromiumAuthRealm(t *testing.T) {
	b := startChromium(t, "about:blank")
	for name, realm := range map[string]string{
		"html":    `<img src=x onerror=alert(1)>"'</title><script>alert(2)</script>`,
		"long":    strings.Repeat("é", 3000),
		"control": "a\x01b\x07c\x1bd‮e f",
		"latin1":  "caf\xe9\xff\xfe",
	} {
		a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header()["Www-Authenticate"] = []string{`Basic realm="` + strings.ReplaceAll(realm, `"`, `\"`) + `"`}
			w.WriteHeader(http.StatusUnauthorized)
		}))
		open(b, a.URL+"/"+name)
		chromiumUntil(t, b, name, func(s screenproto.State) bool { return s.Auth == a.URL })
		s := b.state()
		var buf bytes.Buffer
		if err := screenproto.WriteEvent(&buf, screenproto.Event{State: &s}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := screenproto.ReadEvent(bufio.NewReader(&buf)); err != nil || len(s.Realm) > screenproto.MaxRealm || s.Realm == "" {
			t.Errorf("%s: %v, %d bytes", name, err, len(s.Realm))
		}
		a.Close()
	}
}

// TestChromiumAuthPost: a form posted meets the challenge: the credential
// lets the POST go on.
func TestChromiumAuthPost(t *testing.T) {
	rec := &seen{}
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch {
		case r.URL.Path == "/form":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<form method=post action=/post><input name=q value=1></form>`))
		case good(r, "basic", "P"):
			r.ParseForm()
			fmt.Fprintf(w, "<h1>welcome %s %s</h1>", r.Method, r.PostForm.Get("q"))
		default:
			challengeOf(w, "basic", "P")
		}
	}))
	defer a.Close()
	b := startChromium(t, "about:blank")
	open(b, a.URL+"/form")
	chromiumUntil(t, b, "form", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/form") && !s.Loading })
	evaluate(t, b, "document.forms[0].submit(), ''")
	chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == a.URL })
	signIn(b, a.URL, chromiumPassword)
	chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && strings.HasSuffix(s.URL, "/post") && !s.Loading })
	if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "welcome POST 1") {
		t.Fatalf("body %q; %s", v, rec)
	}
}

// TestChromiumStartSideEffect: a first page opened at the browser's start
// that answers is asked once.
func TestChromiumStartSideEffect(t *testing.T) {
	var hits atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/act" {
			hits.Add(1)
		}
		w.Write([]byte("<h1>done</h1>"))
	}))
	defer a.Close()
	b := startChromium(t, a.URL+"/act?do=1")
	chromiumUntil(t, b, "page", func(s screenproto.State) bool { return strings.Contains(s.URL, "/act") && !s.Loading })
	time.Sleep(5 * time.Second)
	if hits.Load() != 1 {
		t.Fatalf("%d hits, state %+v", hits.Load(), b.state())
	}
}

// TestChromiumAuthLoad: pausing the documents costs little, on a page of
// many frames.
func TestChromiumAuthLoad(t *testing.T) {
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			var sb strings.Builder
			sb.WriteString("<body>")
			for i := 0; i < 40; i++ {
				fmt.Fprintf(&sb, `<iframe src="/small?%d"></iframe><img src="/img?%d">`, i, i)
			}
			sb.WriteString("<p>" + strings.Repeat("x", 2<<20) + "</p></body>")
			w.Write([]byte(sb.String()))
			return
		}
		w.Write([]byte("<p>small</p>"))
	}))
	defer a.Close()
	b := startChromium(t, "about:blank")
	measure := func() time.Duration {
		var d []time.Duration
		for i := 0; i < 5; i++ {
			open(b, "about:blank")
			chromiumUntil(t, b, "blank", func(s screenproto.State) bool { return s.URL == "about:blank" && !s.Loading })
			start := time.Now()
			open(b, fmt.Sprintf("%s/big?%d", a.URL, i))
			time.Sleep(50 * time.Millisecond)
			chromiumUntil(t, b, "loaded", func(s screenproto.State) bool { return strings.Contains(s.URL, "/big") && !s.Loading })
			d = append(d, time.Since(start))
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[2]
	}
	with := measure()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	if err := b.c.call(ctx, b.front().session, "Fetch.disable", nil, nil); err != nil {
		t.Fatal(err)
	}
	without := measure()
	t.Logf("median load: paused documents %v, none %v", with, without)
	if with > 2*without+2*time.Second {
		t.Errorf("paused documents %v, none %v", with, without)
	}
}

// TestChromiumRegression: with the documents paused, the login form's fill
// still types, the history after an HTTP sign-in has one entry for it,
// back and forward and reload keep the page, and a download neither hangs
// the page nor goes unrequested.
func TestChromiumRegression(t *testing.T) {
	var dl atomic.Int32
	rec := &seen{}
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch r.URL.Path {
		case "/login":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<form method=post action=/login><input name=user><input type=password name=pw></form>`))
		case "/dl":
			dl.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="x.bin"`)
			w.Write([]byte("0123456789"))
		case "/plain":
			w.Write([]byte("<h1>plain</h1>"))
		default:
			if good(r, "basic", "H") {
				w.Write([]byte("<h1>secret</h1>"))
				return
			}
			challengeOf(w, "basic", "H")
		}
	}))
	defer a.Close()
	b := startChromium(t, "about:blank")
	open(b, a.URL+"/login")
	chromiumUntil(t, b, "login", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/login") && !s.Loading })
	time.Sleep(time.Second)
	if got := b.apply(screenproto.Command{Op: screenproto.OpFill, Origin: a.URL, User: "bob", Password: chromiumPassword}); got != screenproto.FillDone {
		t.Errorf("fill %q", got)
	}
	if v := evaluate(t, b, "document.querySelector('[name=user]').value + '/' + document.querySelector('[name=pw]').value.length"); v != fmt.Sprintf("bob/%d", len(chromiumPassword)) {
		t.Errorf("typed %q", v)
	}
	open(b, a.URL+"/plain")
	chromiumUntil(t, b, "plain", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/plain") && !s.Loading })
	open(b, a.URL+"/h/")
	chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == a.URL })
	signIn(b, a.URL, chromiumPassword)
	chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && strings.HasSuffix(s.URL, "/h/") && !s.Loading })
	if h := chromiumHistory(t, b); len(h) != 4 || h[3] != "*"+a.URL+"/h/" {
		t.Errorf("history after sign-in: %v", h)
	}
	b.apply(screenproto.Command{Op: screenproto.OpBack})
	chromiumUntil(t, b, "back", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/plain") && s.Forward && !s.Loading })
	b.apply(screenproto.Command{Op: screenproto.OpForward})
	chromiumUntil(t, b, "forward", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/h/") && !s.Loading })
	time.Sleep(time.Second)
	if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "secret") || b.state().Auth != "" {
		t.Errorf("after forward: %q %+v", v, b.state())
	}
	b.apply(screenproto.Command{Op: screenproto.OpReload})
	time.Sleep(3 * time.Second)
	chromiumUntil(t, b, "reloaded", func(s screenproto.State) bool { return !s.Loading })
	if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "secret") || b.state().Auth != "" {
		t.Errorf("after reload: %q %+v", v, b.state())
	}
	open(b, a.URL+"/dl")
	time.Sleep(4 * time.Second)
	if dl.Load() != 1 || b.state().Loading {
		t.Errorf("download: %d requests, %+v", dl.Load(), b.state())
	}
}

// TestChromiumAuthRepeat: the sign-in, many times in one browser (a new
// server each time; RELAIS_CHROMIUM_REPEAT times, 10 by default).
func TestChromiumAuthRepeat(t *testing.T) {
	n := 10
	if v := os.Getenv("RELAIS_CHROMIUM_REPEAT"); v != "" {
		fmt.Sscan(v, &n)
	}
	b := startChromium(t, "about:blank")
	for i := 0; i < n; i++ {
		rec := &seen{}
		srv := authServer(t, rec, "basic", "Transmission", nil)
		address := srv.URL + "/transmission/web/"
		open(b, address)
		chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
		if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
			t.Fatalf("%d: %s", i, got)
		}
		ok := false
		for limit := time.Now().Add(10 * time.Second); time.Now().Before(limit); time.Sleep(50 * time.Millisecond) {
			if s := b.state(); s.Auth == "" && s.URL == address {
				ok = true
				break
			}
		}
		if !ok {
			t.Errorf("run %d stuck: state %+v; requests: %s", i, b.state(), rec)
		}
	}
}

// keys sends keystrokes to the X display as a user would.
func keys(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("xdotool", args...)
	cmd.Env = append(os.Environ(), "DISPLAY="+os.Getenv("RELAIS_CHROMIUM_DISPLAY"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("xdotool %v: %v %s", args, err, out)
	}
}

// TestChromiumHeadful: in a window (RELAIS_CHROMIUM_DISPLAY), the
// browser's own sign-in box once the challenge is left to it: the hub's
// answer while it is open; the user's cancel then the hub's answer; the
// user typing by hand after a wrong credential.
func TestChromiumHeadful(t *testing.T) {
	if os.Getenv("RELAIS_CHROMIUM_DISPLAY") == "" {
		t.Skip("RELAIS_CHROMIUM_DISPLAY not set")
	}
	withAuthTimes(t, 2*time.Second, 30*time.Second)
	body := func(t *testing.T, b *browser) string {
		return evaluate(t, b, "location.href + ' :: ' + document.body.innerText")
	}
	start := func(t *testing.T) (*browser, *httptest.Server, *seen) {
		rec := &seen{}
		srv := authServer(t, rec, "basic", "Zone", nil)
		b := startChromium(t, "about:blank")
		open(b, srv.URL+"/a/")
		chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
		// The browser's box.
		time.Sleep(4 * time.Second)
		return b, srv, rec
	}
	t.Run("hub answers while the box is open", func(t *testing.T) {
		b, srv, rec := start(t)
		signIn(b, srv.URL, chromiumPassword)
		chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading })
		time.Sleep(time.Second)
		if v := body(t, b); !strings.Contains(v, "welcome") {
			t.Fatalf("%s; %s", v, rec)
		}
		if h := chromiumHistory(t, b); len(h) != 2 {
			t.Errorf("history %v", h)
		}
	})
	t.Run("user cancels then hub answers", func(t *testing.T) {
		b, srv, rec := start(t)
		keys(t, "key", "Escape")
		time.Sleep(2 * time.Second)
		if v := body(t, b); !strings.Contains(v, "refused") || b.state().Auth != srv.URL {
			t.Fatalf("after Escape: %s %+v", v, b.state())
		}
		signIn(b, srv.URL, chromiumPassword)
		time.Sleep(4 * time.Second)
		if v := body(t, b); !strings.Contains(v, "welcome") {
			t.Errorf("not opened: %s; %s", v, rec)
		}
	})
	t.Run("released, typed by hand at once", func(t *testing.T) {
		withAuthTimes(t, time.Hour, 30*time.Second)
		rec := &seen{}
		srv := authServer(t, rec, "basic", "Zone", nil)
		b := startChromium(t, "about:blank")
		open(b, srv.URL+"/a/")
		chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
		b.apply(screenproto.Command{Op: screenproto.OpRelease, Origin: srv.URL})
		time.Sleep(2 * time.Second)
		keys(t, "type", "--delay", "40", "admin")
		keys(t, "key", "Tab")
		keys(t, "type", "--delay", "40", chromiumPassword)
		keys(t, "key", "Return")
		time.Sleep(4 * time.Second)
		if v := body(t, b); !strings.Contains(v, "welcome") {
			t.Errorf("hand typing: %s; %s", v, rec)
		}
	})
	t.Run("wrong credential then typed by hand", func(t *testing.T) {
		b, srv, rec := start(t)
		signIn(b, srv.URL, "wrong")
		// Asked again, then left to the browser's box.
		time.Sleep(5 * time.Second)
		if b.state().Auth != srv.URL {
			t.Fatalf("lost: %+v", b.state())
		}
		keys(t, "type", "--delay", "40", "admin")
		keys(t, "key", "Tab")
		keys(t, "type", "--delay", "40", chromiumPassword)
		keys(t, "key", "Return")
		time.Sleep(4 * time.Second)
		if v := body(t, b); !strings.Contains(v, "welcome") {
			t.Errorf("hand typing: %s; %s", v, rec)
		}
	})
}
