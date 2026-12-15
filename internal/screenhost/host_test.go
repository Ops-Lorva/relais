package screenhost

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// fakeExec starts no program: the X server is a goroutine speaking a
// line of RFB on the requested socket, the browser does nothing.
type fakeExec struct {
	mu          sync.Mutex
	started     []Command
	procs       []*fakeProc
	killedUIDs  []int
	failBrowser bool
	chromes     []*fakeChrome
}

type fakeProc struct {
	mu     sync.Mutex
	killed bool
	closer io.Closer
}

func (p *fakeProc) Kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.killed = true
	if p.closer != nil {
		p.closer.Close()
	}
}

func (p *fakeProc) isKilled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.killed
}

func argAfter(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func (f *fakeExec) Start(c Command) (Process, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := &fakeProc{}
	switch filepath.Base(c.Path) {
	case "Xvnc":
		ln, err := net.Listen("unix", argAfter(c.Args, "-rfbunixpath"))
		if err != nil {
			return nil, err
		}
		fmt.Fprintln(c.ExtraFiles[0], "7")
		go func() {
			for {
				rfb, err := ln.Accept()
				if err != nil {
					return
				}
				io.WriteString(rfb, "RFB 003.008\n")
				go func() { io.Copy(rfb, rfb); rfb.Close() }()
			}
		}()
		p.closer = ln
	case "chromium":
		if f.failBrowser {
			return nil, errors.New("exec: no chromium")
		}
		if len(c.ExtraFiles) == 2 && slices.Contains(c.Args, "--remote-debugging-pipe") {
			ch := newFakeChrome(dup(log.Default(), c.ExtraFiles[0]), dup(log.Default(), c.ExtraFiles[1]), c.Args[len(c.Args)-1])
			f.chromes = append(f.chromes, ch)
			p.closer = ch.out
		}
	}
	f.started = append(f.started, c)
	f.procs = append(f.procs, p)
	return p, nil
}

func (f *fakeExec) KillUID(uid int) {
	f.mu.Lock()
	f.killedUIDs = append(f.killedUIDs, uid)
	f.mu.Unlock()
}

func (f *fakeExec) snapshot() ([]Command, []*fakeProc, []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.started), slices.Clone(f.procs), slices.Clone(f.killedUIDs)
}

type hostFixture struct {
	t      *testing.T
	exec   *fakeExec
	host   *Host
	socket string
	cfg    Config
}

func newHostFixture(t *testing.T, edit func(*Config)) *hostFixture {
	t.Helper()
	f := &hostFixture{t: t, exec: &fakeExec{}}
	f.cfg = Config{Proxy: filepath.Join(t.TempDir(), "proxy.sock"), WorkDir: t.TempDir(), FirstUID: os.Getuid(), Max: 1,
		Browser: "/fake/chromium", XServer: "/fake/Xvnc", Exec: f.exec, ProcRoot: "testdata/proc",
		Chown: func(string, int, int) error { return nil }}
	if edit != nil {
		edit(&f.cfg)
	}
	h, err := New(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.host = h
	f.socket = filepath.Join(t.TempDir(), "screen.sock")
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	go h.Serve(ln)
	t.Cleanup(func() { h.Close() })
	return f
}

// open asks for a screen; it returns the connection and the reason (""
// when ready).
func (f *hostFixture) open(line string) (net.Conn, *bufio.Reader, string) {
	f.t.Helper()
	c, err := net.Dial("unix", f.socket)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	io.WriteString(c, line)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	if err := screenproto.ReadResponse(r); err != nil {
		return c, r, err.Error()
	}
	return c, r, ""
}

func request(t *testing.T, url string, w, h int) string {
	tok, _ := screenproto.NewToken()
	var b bytes.Buffer
	if err := screenproto.WriteRequest(&b, screenproto.Request{URL: url, Width: w, Height: h, Token: tok}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for limit := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(limit) {
			t.Fatal(what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSessionLifecycle(t *testing.T) {
	f := newHostFixture(t, nil)
	uid := os.Getuid()
	dir := filepath.Join(f.cfg.WorkDir, fmt.Sprint(uid))

	c, r, reason := f.open(request(t, "https://10.0.0.1:8443/ui", 5000, 10))
	if reason != "" {
		t.Fatalf("refused: %s", reason)
	}
	if line, err := r.ReadString('\n'); err != nil || line != "RFB 003.008\n" {
		t.Fatalf("RFB %q %v", line, err)
	}
	io.WriteString(c, "ping\n")
	if line, _ := r.ReadString('\n'); line != "ping\n" {
		t.Fatalf("relay %q", line)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("session directory: %v %v", fi, err)
	}

	started, _, _ := f.exec.snapshot()
	if len(started) != 2 {
		t.Fatalf("started %d programs", len(started))
	}
	x, b := started[0], started[1]
	for _, cmd := range started {
		if cmd.UID != uid || cmd.GID != uid {
			t.Errorf("%s runs as %d:%d", cmd.Path, cmd.UID, cmd.GID)
		}
		// TMPDIR too: Chromium leaves a scoped directory there, which a
		// later session of the same uid must not find.
		if !slices.Contains(cmd.Env, "HOME="+dir) || !slices.Contains(cmd.Env, "TMPDIR="+dir) ||
			!slices.Contains(cmd.Env, "XAUTHORITY="+filepath.Join(dir, "Xauthority")) {
			t.Errorf("%s env %v", cmd.Path, cmd.Env)
		}
	}
	for _, want := range [][]string{{"-rfbunixmode", "0600"}, {"-geometry", "1920x480"}, {"-auth", filepath.Join(dir, "Xauthority")},
		{"-rfbunixpath", filepath.Join(dir, "rfb.sock")}, {"-nolisten", "tcp"}} {
		if argAfter(x.Args, want[0]) != want[1] {
			t.Errorf("X server %s = %q", want[0], argAfter(x.Args, want[0]))
		}
	}
	for _, want := range []string{"--kiosk", "--ignore-certificate-errors", "--proxy-bypass-list=<-loopback>",
		"--user-data-dir=" + filepath.Join(dir, "profile"), "--window-size=1920,480"} {
		if !slices.Contains(b.Args, want) {
			t.Errorf("browser lacks %s: %v", want, b.Args)
		}
	}
	if b.Args[len(b.Args)-1] != "https://10.0.0.1:8443/ui" {
		t.Errorf("browser URL %q", b.Args[len(b.Args)-1])
	}
	if !slices.ContainsFunc(b.Args, func(a string) bool { return strings.HasPrefix(a, "--proxy-server=http://127.0.0.1:") }) {
		t.Errorf("browser proxy %v", b.Args)
	}
	for _, a := range b.Args {
		if strings.Contains(a, "no-sandbox") {
			t.Errorf("browser without sandbox: %s", a)
		}
	}
	if !slices.Contains(b.Env, "DISPLAY=:7") {
		t.Errorf("browser env %v", b.Env)
	}

	// The only uid is taken.
	if _, _, reason := f.open(request(t, "http://10.0.0.2/", 0, 0)); reason != screenproto.ReasonBusy {
		t.Fatalf("second session: %q", reason)
	}

	c.Close()
	eventually(t, "session not cleaned", func() bool {
		_, procs, killed := f.exec.snapshot()
		_, err := os.Stat(dir)
		return slices.Contains(killed, uid) && procs[0].isKilled() && procs[1].isKilled() && os.IsNotExist(err)
	})
	// The uid is free again.
	eventually(t, "uid not released", func() bool {
		_, _, reason := f.open(request(t, "http://10.0.0.2/", 0, 0))
		return reason == ""
	})
}

func TestInvalidRequestRefused(t *testing.T) {
	f := newHostFixture(t, nil)
	tok, _ := screenproto.NewToken()
	for _, line := range []string{"x\n", `{"url":"http://example.com/","token":"` + tok + `"}` + "\n",
		`{"url":"http://10.0.0.1/","token":"short"}` + "\n", `{"url":"http://127.0.0.1/","token":"` + tok + `"}` + "\n"} {
		if _, _, reason := f.open(line); reason != screenproto.ReasonInvalid {
			t.Errorf("%q: %q", line, reason)
		}
	}
	if started, _, _ := f.exec.snapshot(); len(started) != 0 {
		t.Fatalf("started %v", started)
	}
	if _, _, reason := f.open(request(t, "http://10.0.0.1/", 0, 0)); reason != "" {
		t.Fatalf("uid lost to invalid requests: %q", reason)
	}
}

// TestProbeIgnored: a connection closed before any byte is the hub
// checking that relais-screen answers: nothing is logged nor started.
// syncBuffer is a log output read while sessions may write to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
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

func TestProbeIgnored(t *testing.T) {
	var logs syncBuffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	f := newHostFixture(t, nil)
	c, err := net.Dial("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	// A request after the probe is served: the probe has ended.
	if _, _, reason := f.open(request(t, "http://10.0.0.1/", 0, 0)); reason != "" {
		t.Fatalf("after a probe: %q", reason)
	}
	// Every session over, nothing more to log.
	f.host.Close()
	if strings.Contains(logs.String(), "EOF") {
		t.Errorf("probe logged: %s", logs.String())
	}
}

func TestUnavailableWithoutPrograms(t *testing.T) {
	f := newHostFixture(t, func(c *Config) { c.Browser = "" })
	if _, _, reason := f.open(request(t, "http://10.0.0.1/", 0, 0)); reason != screenproto.ReasonUnavailable {
		t.Fatalf("%q", reason)
	}
}

func TestCleanupOnStartFailure(t *testing.T) {
	f := newHostFixture(t, nil)
	f.exec.failBrowser = true
	uid := os.Getuid()
	if _, _, reason := f.open(request(t, "http://10.0.0.1/", 0, 0)); reason != screenproto.ReasonStart {
		t.Fatalf("%q", reason)
	}
	eventually(t, "failed session not cleaned", func() bool {
		_, procs, killed := f.exec.snapshot()
		_, err := os.Stat(filepath.Join(f.cfg.WorkDir, fmt.Sprint(uid)))
		return len(procs) == 1 && procs[0].isKilled() && slices.Contains(killed, uid) && os.IsNotExist(err)
	})
	f.exec.mu.Lock()
	f.exec.failBrowser = false
	f.exec.mu.Unlock()
	if _, _, reason := f.open(request(t, "http://10.0.0.1/", 0, 0)); reason != "" {
		t.Fatalf("uid not released after failure: %q", reason)
	}
}

func TestMemoryLimitEndsSession(t *testing.T) {
	// testdata/proc gives 800 MB to uid 20001.
	f := newHostFixture(t, func(c *Config) { c.FirstUID = 20001; c.MemoryEvery = 5 * time.Millisecond })
	c, r, reason := f.open(request(t, "http://10.0.0.1/", 0, 0))
	if reason != "" {
		t.Fatal(reason)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	io.ReadAll(r)
	eventually(t, "session over the limit not cleaned", func() bool {
		_, _, killed := f.exec.snapshot()
		return slices.Contains(killed, 20001)
	})
}

// TestBrowserExitEndsSession: the browser quitting (its last tab closed)
// ends the session at once, instead of a black screen until idle.
func TestBrowserExitEndsSession(t *testing.T) {
	f := newHostFixture(t, nil)
	c, r, reason := f.open(request(t, "http://10.0.0.1/", 0, 0))
	if reason != "" {
		t.Fatal(reason)
	}
	var ch *fakeChrome
	eventually(t, "no browser", func() bool {
		f.exec.mu.Lock()
		defer f.exec.mu.Unlock()
		if len(f.exec.chromes) > 0 {
			ch = f.exec.chromes[0]
		}
		return ch != nil
	})
	ch.out.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(r); err != nil {
		t.Fatalf("session survived its browser: %v", err)
	}
	eventually(t, "session not cleaned", func() bool {
		_, _, killed := f.exec.snapshot()
		return slices.Contains(killed, os.Getuid())
	})
}

func TestHostCloseEndsSessions(t *testing.T) {
	f := newHostFixture(t, nil)
	c, r, reason := f.open(request(t, "http://10.0.0.1/", 0, 0))
	if reason != "" {
		t.Fatal(reason)
	}
	f.host.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(r); err != nil {
		t.Fatalf("session survived: %v", err)
	}
	_, procs, killed := f.exec.snapshot()
	if !slices.Contains(killed, os.Getuid()) || !procs[0].isKilled() {
		t.Fatal("Close returned before cleaning")
	}
}

func TestNewRejectsUIDRange(t *testing.T) {
	for _, c := range []Config{
		{FirstUID: 0, Max: 1}, {FirstUID: screenproto.SocketGID - 1, Max: 2}, {FirstUID: screenproto.SocketGID, Max: 1},
		{FirstUID: 20001, Max: 0}, {FirstUID: 20001, Max: screenproto.MaxMax + 1},
	} {
		c.WorkDir, c.Proxy = t.TempDir(), "/x"
		if _, err := New(c); err == nil {
			t.Errorf("%d+%d accepted", c.FirstUID, c.Max)
		}
	}
}

func TestUIDPool(t *testing.T) {
	p := newUIDPool(20001, 2)
	a, ok1 := p.take()
	b, ok2 := p.take()
	if !ok1 || !ok2 || a == b || a < 20001 || a > 20002 || b < 20001 || b > 20002 {
		t.Fatal(a, b, ok1, ok2)
	}
	if _, ok := p.take(); ok {
		t.Fatal("pool not exhausted")
	}
	p.put(a)
	if c, ok := p.take(); !ok || c != a {
		t.Fatal(c, ok)
	}
}

func TestXauthority(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Xauthority")
	if err := writeXauthority(path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	r := bytes.NewReader(b)
	var family uint16
	binary.Read(r, binary.BigEndian, &family)
	field := func() []byte {
		var n uint16
		binary.Read(r, binary.BigEndian, &n)
		v := make([]byte, n)
		io.ReadFull(r, v)
		return v
	}
	addr, num, name, cookie := field(), field(), field(), field()
	if family != 0xffff || len(addr) != 0 || len(num) != 0 || string(name) != "MIT-MAGIC-COOKIE-1" || len(cookie) != 16 || r.Len() != 0 {
		t.Fatalf("%x %q %q %q %x", family, addr, num, name, cookie)
	}
	if bytes.Equal(cookie, make([]byte, 16)) {
		t.Fatal("empty cookie")
	}
}

func TestSweepX11(t *testing.T) {
	tmp := t.TempDir()
	os.Mkdir(filepath.Join(tmp, ".X11-unix"), 0o777)
	for _, n := range []string{".X7-lock", ".X11-unix/X7", "keep"} {
		os.WriteFile(filepath.Join(tmp, n), nil, 0o600)
	}
	sweepX11(tmp, os.Getuid()+1)
	if _, err := os.Stat(filepath.Join(tmp, ".X7-lock")); err != nil {
		t.Fatal("another uid's lock removed")
	}
	sweepX11(tmp, os.Getuid())
	for n, gone := range map[string]bool{".X7-lock": true, ".X11-unix/X7": true, "keep": false} {
		if _, err := os.Stat(filepath.Join(tmp, n)); os.IsNotExist(err) != gone {
			t.Errorf("%s: %v", n, err)
		}
	}
}
