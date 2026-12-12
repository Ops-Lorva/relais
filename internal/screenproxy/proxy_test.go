package screenproxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// fakeFlux is a stream over a real connection.
type fakeFlux struct{ net.Conn }

func (fakeFlux) Taille(int, int) error { return nil }
func (fakeFlux) Break() error          { return nil }

// fakeAgents stands for the gateway: each target maps to a local address,
// or to an error as the gateway reports it.
type fakeAgents struct {
	mu      sync.Mutex
	targets map[string]string
	errs    map[string]error
	calls   []call
	opened  []net.Conn
}

type call struct {
	box int64
	o   agentproto.OuvrirFlux
}

func (f *fakeAgents) OuvrirFlux(ctx context.Context, box int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{box, o})
	if err := f.errs[o.Cible]; err != nil {
		return nil, err
	}
	addr, ok := f.targets[o.Cible]
	if !ok {
		return nil, errors.New("passerelle: flux refusé : connexion refusée")
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	f.opened = append(f.opened, c)
	return fakeFlux{c}, nil
}

func (f *fakeAgents) callList() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

type fixture struct {
	t      *testing.T
	agents *fakeAgents
	proxy  *Proxy
	socket string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, agents: &fakeAgents{targets: map[string]string{}, errs: map[string]error{}}}
	f.socket = filepath.Join(t.TempDir(), "proxy.sock")
	ln, err := Listen(f.socket, -1)
	if err != nil {
		t.Fatal(err)
	}
	f.proxy = New(f.agents)
	go f.proxy.Serve(ln)
	t.Cleanup(func() { f.proxy.Close() })
	return f
}

// dial opens proxy.sock with the token line.
func (f *fixture) dial(token string) net.Conn {
	f.t.Helper()
	c, err := net.Dial("unix", f.socket)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	io.WriteString(c, screenproto.TokenLine(token))
	return c
}

// client is a browser whose proxy is the session.
func (f *fixture) client(s *Session) *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "screen-proxy"}),
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return f.dial(s.Token()), nil
		},
		DisableKeepAlives: true,
	}}
}

func (f *fixture) open(box int64) *Session {
	f.t.Helper()
	s, err := f.proxy.Open(box)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// backend serves h on a loopback address, reached through target.
func (f *fixture) backend(target string, h http.Handler) {
	srv := httptest.NewServer(h)
	f.t.Cleanup(srv.Close)
	f.agents.mu.Lock()
	f.agents.targets[target] = srv.Listener.Addr().String()
	f.agents.mu.Unlock()
}

func connect(t *testing.T, c net.Conn, host string) (*http.Response, *bufio.Reader) {
	t.Helper()
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host)
	r := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	rep, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatalf("CONNECT %s: %v", host, err)
	}
	return rep, r
}

func TestRefusesHostsOutsideSiteNetwork(t *testing.T) {
	f := newFixture(t)
	s := f.open(1)
	cl := f.client(s)
	for _, u := range []string{"http://example.com/", "http://8.8.8.8/", "http://127.0.0.1:1/", "http://[::1]/",
		"http://169.254.169.254/latest/", "http://[fe80::1]/", "http://224.0.0.1/"} {
		rep, err := cl.Get(u)
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		body, _ := io.ReadAll(rep.Body)
		rep.Body.Close()
		if rep.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "Relais") {
			t.Errorf("%s: %d %q", u, rep.StatusCode, body)
		}
	}
	for _, line := range []string{"GET ftp://10.0.0.1/ HTTP/1.1", "GET / HTTP/1.1"} {
		c := f.dial(s.Token())
		fmt.Fprintf(c, "%s\r\nHost: 10.0.0.1\r\n\r\n", line)
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if rep, err := http.ReadResponse(bufio.NewReader(c), nil); err != nil || rep.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %v %v", line, rep, err)
		}
	}
	for _, h := range []string{"example.com:443", "127.0.0.1:22", "1.1.1.1:443", "169.254.1.1:443", "[fe80::1]:443", "10.0.0.1:0", "10.0.0.1"} {
		rep, _ := connect(t, f.dial(s.Token()), h)
		if rep.StatusCode != http.StatusForbidden {
			t.Errorf("CONNECT %s: %d", h, rep.StatusCode)
		}
	}
	if c := f.agents.callList(); len(c) != 0 {
		t.Fatalf("streams opened: %+v", c)
	}
}

func TestUnknownTokenRefused(t *testing.T) {
	f := newFixture(t)
	f.open(1)
	other, _ := screenproto.NewToken()
	for _, tok := range []string{other, "not-a-token"} {
		c := f.dial(tok)
		fmt.Fprintf(c, "CONNECT 10.0.0.1:443 HTTP/1.1\r\nHost: 10.0.0.1:443\r\n\r\n")
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := c.Read(make([]byte, 64)); err == nil || n > 0 {
			t.Errorf("token %q: read %d, %v", tok, n, err)
		}
	}
	if c := f.agents.callList(); len(c) != 0 {
		t.Fatalf("streams opened: %+v", c)
	}
}

func TestStreamsOnlyToSessionBox(t *testing.T) {
	f := newFixture(t)
	f.backend("10.0.0.1:80", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	s1, s2 := f.open(1), f.open(2)
	for _, s := range []*Session{s1, s2, s1} {
		rep, err := f.client(s).Get("http://10.0.0.1/")
		if err != nil {
			t.Fatal(err)
		}
		rep.Body.Close()
		calls := f.agents.callList()
		last := calls[len(calls)-1]
		if rep.StatusCode != 200 || last.box != s.BoxID() || last.o.Type != agentproto.TypeTCP || last.o.Cible != "10.0.0.1:80" {
			t.Fatalf("session %d: %d %+v", s.BoxID(), rep.StatusCode, last)
		}
	}
	if len(f.agents.callList()) != 3 {
		t.Fatalf("calls %+v", f.agents.callList())
	}
}

func TestConnectRelaysBytes(t *testing.T) {
	f := newFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.Copy(c, c)
	}()
	f.agents.targets["[fd00::7]:8443"] = ln.Addr().String()
	s := f.open(3)
	c := f.dial(s.Token())
	rep, r := connect(t, c, "[fd00::7]:8443")
	if rep.StatusCode != 200 {
		t.Fatalf("CONNECT: %d", rep.StatusCode)
	}
	io.WriteString(c, "\x16\x03\x01 hello")
	buf := make([]byte, 9)
	if _, err := io.ReadFull(r, buf); err != nil || string(buf) != "\x16\x03\x01 hello" {
		t.Fatalf("%q %v", buf, err)
	}
	if calls := f.agents.callList(); len(calls) != 1 || calls[0].box != 3 || calls[0].o.Cible != "[fd00::7]:8443" {
		t.Fatalf("%+v", calls)
	}
}

func TestHopByHopHeadersRemoved(t *testing.T) {
	f := newFixture(t)
	seen := make(chan http.Header, 1)
	f.backend("192.168.1.1:8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		w.Header().Set("Connection", "X-Hop")
		w.Header().Set("X-Hop", "1")
		w.Header().Set("Keep-Alive", "timeout=5")
		w.Header().Set("Proxy-Authenticate", "Basic")
		w.Header().Set("X-Kept", "1")
		io.WriteString(w, "body")
	}))
	s := f.open(1)
	c := f.dial(s.Token())
	io.WriteString(c, "GET http://192.168.1.1:8080/x HTTP/1.1\r\nHost: 192.168.1.1:8080\r\n"+
		"Connection: X-Custom\r\nX-Custom: 1\r\nProxy-Connection: keep-alive\r\nProxy-Authorization: Basic eA==\r\n"+
		"Keep-Alive: 300\r\nTe: trailers\r\nUpgrade: h2c\r\nX-Kept: 1\r\n\r\n")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	rep, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(rep.Body)
	if rep.StatusCode != 200 || string(body) != "body" {
		t.Fatalf("%d %q", rep.StatusCode, body)
	}
	h := <-seen
	for _, k := range []string{"Connection", "X-Custom", "Proxy-Connection", "Proxy-Authorization", "Keep-Alive", "Te", "Upgrade"} {
		if h.Get(k) != "" {
			t.Errorf("request header %s reached the device", k)
		}
	}
	if h.Get("X-Kept") == "" {
		t.Error("X-Kept dropped")
	}
	for _, k := range []string{"X-Hop", "Keep-Alive", "Proxy-Authenticate"} {
		if rep.Header.Get(k) != "" {
			t.Errorf("response header %s reached the browser", k)
		}
	}
	if rep.Header.Get("X-Kept") == "" {
		t.Error("response X-Kept dropped")
	}
}

func TestAgentRefusalAndUnreachable(t *testing.T) {
	f := newFixture(t)
	f.agents.errs["10.0.0.9:80"] = errors.New("passerelle: flux refusé : cible refusée")
	f.agents.errs["10.0.0.9:443"] = errors.New("passerelle: flux refusé : cible refusée")
	f.agents.errs["10.0.0.8:80"] = errors.New("passerelle: flux refusé : connexion refusée")
	f.agents.errs["10.0.0.8:443"] = errors.New("passerelle: boîtier hors ligne")
	s := f.open(1)
	for u, want := range map[string]int{"http://10.0.0.9/": 403, "http://10.0.0.8/": 502} {
		rep, err := f.client(s).Get(u)
		if err != nil {
			t.Fatal(err)
		}
		rep.Body.Close()
		if rep.StatusCode != want {
			t.Errorf("%s: %d, want %d", u, rep.StatusCode, want)
		}
	}
	for h, want := range map[string]int{"10.0.0.9:443": 403, "10.0.0.8:443": 502} {
		if rep, _ := connect(t, f.dial(s.Token()), h); rep.StatusCode != want {
			t.Errorf("CONNECT %s: %d, want %d", h, rep.StatusCode, want)
		}
	}
}

func TestClosingSessionCutsItsConnections(t *testing.T) {
	f := newFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	device := make(chan net.Conn, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			device <- c
		}
	}()
	f.agents.targets["10.0.0.1:443"] = ln.Addr().String()
	s, other := f.open(1), f.open(1)
	c := f.dial(s.Token())
	if rep, _ := connect(t, c, "10.0.0.1:443"); rep.StatusCode != 200 {
		t.Fatalf("CONNECT: %d", rep.StatusCode)
	}
	idle := f.dial(s.Token()) // accepted, no request yet
	time.Sleep(50 * time.Millisecond)
	d := <-device
	defer d.Close()

	s.Close()

	for name, conn := range map[string]net.Conn{"browser": c, "idle": idle, "device": d} {
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Read(make([]byte, 8)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%s connection still open: %v", name, err)
		}
	}
	// The token is gone; the other session still works.
	late := f.dial(s.Token())
	fmt.Fprintf(late, "CONNECT 10.0.0.1:443 HTTP/1.1\r\nHost: 10.0.0.1:443\r\n\r\n")
	late.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := late.Read(make([]byte, 8)); err == nil || n > 0 {
		t.Errorf("closed session's token still served")
	}
	rep, err := f.client(other).Get("http://example.com/")
	if err != nil || rep.StatusCode != 403 {
		t.Fatalf("other session: %v %v", rep, err)
	}
	rep.Body.Close()
}

func TestFluxConnAddresses(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := newFluxConn(fakeFlux{a}, "10.0.0.1:443", nil)
	if c.RemoteAddr().String() != "10.0.0.1:443" || c.LocalAddr() == nil {
		t.Fatal(c.RemoteAddr(), c.LocalAddr())
	}
	go b.Write([]byte("x"))
	if n, err := c.Read(make([]byte, 1)); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal("second Close:", err)
	}
}

// TestSessionBoundToHosts: a session opened with OpenOnly reaches its hosts
// and refuses any other one, by plain http as by CONNECT, before any
// stream is opened.
func TestSessionBoundToHosts(t *testing.T) {
	f := newFixture(t)
	f.backend("10.0.0.1:80", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	s, err := f.proxy.OpenOnly(1, []netip.AddrPort{netip.MustParseAddrPort("10.0.0.1:80"), netip.MustParseAddrPort("10.0.0.1:443")})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := f.client(s).Get("http://10.0.0.1/")
	if err != nil {
		t.Fatal(err)
	}
	rep.Body.Close()
	if rep.StatusCode != 200 {
		t.Fatalf("bound host: %d", rep.StatusCode)
	}
	for _, u := range []string{"http://10.0.0.2/", "http://10.0.0.1:8080/"} {
		rep, err := f.client(s).Get(u)
		if err != nil {
			t.Fatal(err)
		}
		rep.Body.Close()
		if rep.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", u, rep.StatusCode)
		}
	}
	for _, h := range []string{"10.0.0.2:443", "10.0.0.1:8443"} {
		if rep, _ := connect(t, f.dial(s.Token()), h); rep.StatusCode != http.StatusForbidden {
			t.Errorf("CONNECT %s: %d", h, rep.StatusCode)
		}
	}
	if rep, _ := connect(t, f.dial(s.Token()), "10.0.0.1:443"); rep.StatusCode == http.StatusForbidden {
		t.Errorf("CONNECT bound host refused")
	}
	for _, c := range f.agents.callList() {
		if c.o.Cible != "10.0.0.1:80" && c.o.Cible != "10.0.0.1:443" {
			t.Errorf("stream opened to %s", c.o.Cible)
		}
	}
	if _, err := f.proxy.OpenOnly(1, nil); err == nil {
		t.Error("OpenOnly without host accepted")
	}
}
