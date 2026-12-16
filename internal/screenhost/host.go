// Package screenhost is relais-screen: the neighbour container of the hub
// that renders web screens. It listens on screen.sock; each connection is
// a session with its own uid, taken from a fixed range, a fresh 0700
// directory, an Xvnc speaking RFB on a Unix socket of that directory, and
// a Chromium whose only way out is a loopback relay to the hub's
// proxy.sock. Everything is killed and thrown away at the end of the
// session, error or not. The browser is driven through its DevTools pipe
// (browser.go), which only relais-screen holds, for the hub's control
// channel. See internal/screenproto and docs/web-screen-hub.md.
package screenhost

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// DefaultFirstUID is the first uid of the session range; the range is
// [FirstUID, FirstUID+Max).
const DefaultFirstUID = 20001

const (
	requestTimeout = 5 * time.Second
	screenTimeout  = 8 * time.Second
)

// Command is a program of a session.
type Command struct {
	Path string
	Args []string
	Env  []string
	// UID, GID: the session's account; no supplementary group.
	UID, GID int
	// ExtraFiles become descriptors 3 and up.
	ExtraFiles []*os.File
	// Log receives stdout and stderr (nil: discarded).
	Log io.Writer
}

// Process is a started program.
type Process interface {
	// Kill kills the program's process group.
	Kill()
}

// Exec starts and kills the programs of the sessions: System for real,
// a fake in tests.
type Exec interface {
	// Start starts c in a new process group, under c.UID and c.GID.
	Start(c Command) (Process, error)
	// KillUID kills every process whose real uid is uid.
	KillUID(uid int)
}

// System runs real programs.
type System struct {
	// ProcRoot: /proc.
	ProcRoot string
}

type sysProcess struct{ cmd *exec.Cmd }

func (p sysProcess) Kill() { syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL) }

func (s System) Start(c Command) (Process, error) {
	cmd := exec.Command(c.Path, c.Args...)
	cmd.Env = c.Env
	cmd.ExtraFiles = c.ExtraFiles
	cmd.Stdout, cmd.Stderr = c.Log, c.Log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true,
		Credential: &syscall.Credential{Uid: uint32(c.UID), Gid: uint32(c.GID), Groups: []uint32{}}}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go cmd.Wait()
	return sysProcess{cmd}, nil
}

// KillUID kills uid's processes until none is left (a fork may race the
// first pass), a few passes at most.
func (s System) KillUID(uid int) {
	for range 10 {
		pids, _, err := scanUID(s.ProcRoot, uid)
		if err != nil || len(pids) == 0 {
			return
		}
		for _, pid := range pids {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Config is the setting of a Host.
type Config struct {
	// Proxy: the hub's proxy.sock.
	Proxy string
	// WorkDir: parent of the session directories (root, 0711).
	WorkDir string
	// FirstUID, Max: the session uids, [FirstUID, FirstUID+Max). Each
	// session also runs under the group of the same number.
	FirstUID, Max int
	// Browser, XServer: paths of Chromium and Xvnc; empty when missing.
	Browser, XServer string
	// MemoryLimit (DefaultMemoryLimit), MemoryEvery (DefaultMemoryEvery).
	MemoryLimit int64
	MemoryEvery time.Duration
	// ProcRoot: /proc by default.
	ProcRoot string
	// X11Tmp: where the X server leaves its locks and sockets (/tmp);
	// empty: nothing swept.
	X11Tmp string
	// Exec: System by default.
	Exec Exec
	// Chown: os.Chown by default.
	Chown func(path string, uid, gid int) error
}

// Host serves the sessions.
type Host struct {
	cfg  Config
	uids *uidPool

	mu     sync.Mutex
	lns    []net.Listener
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
	// live: the running sessions, by token, for their control channel.
	live map[string]*session
}

// New checks cfg and returns the host. No session uid may be 0 nor the
// sockets' group: a session must not reach proxy.sock or screen.sock
// itself.
func New(cfg Config) (*Host, error) {
	if cfg.Max < 1 || cfg.Max > screenproto.MaxMax {
		return nil, fmt.Errorf("screenhost: %d sessions: 1 to %d", cfg.Max, screenproto.MaxMax)
	}
	last := cfg.FirstUID + cfg.Max - 1
	if cfg.FirstUID < 1 || cfg.FirstUID <= screenproto.SocketGID && screenproto.SocketGID <= last {
		return nil, fmt.Errorf("screenhost: session uids %d-%d must exclude 0 and %d", cfg.FirstUID, last, screenproto.SocketGID)
	}
	if cfg.WorkDir == "" || cfg.Proxy == "" {
		return nil, errors.New("screenhost: work directory and proxy socket required")
	}
	if cfg.MemoryLimit <= 0 {
		cfg.MemoryLimit = DefaultMemoryLimit
	}
	if cfg.MemoryEvery <= 0 {
		cfg.MemoryEvery = DefaultMemoryEvery
	}
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = "/proc"
	}
	if cfg.Exec == nil {
		cfg.Exec = System{ProcRoot: cfg.ProcRoot}
	}
	if cfg.Chown == nil {
		cfg.Chown = os.Chown
	}
	if err := os.MkdirAll(cfg.WorkDir, 0o711); err != nil {
		return nil, err
	}
	return &Host{cfg: cfg, uids: newUIDPool(cfg.FirstUID, cfg.Max), conns: map[net.Conn]struct{}{}, live: map[string]*session{}}, nil
}

// Listen listens on the Unix socket path, 0660, group gid (unchanged if
// gid < 0). A socket that nobody answers on any more is replaced.
func Listen(path string, gid int) (net.Listener, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		if c, derr := net.DialTimeout("unix", path, time.Second); derr == nil {
			c.Close()
			return nil, err
		}
		if fi, serr := os.Lstat(path); serr != nil || fi.Mode()&os.ModeSocket == 0 {
			return nil, err
		}
		if rerr := os.Remove(path); rerr != nil {
			return nil, err
		}
		if ln, err = net.Listen("unix", path); err != nil {
			return nil, err
		}
	}
	if err := os.Chmod(path, 0o660); err != nil {
		ln.Close()
		return nil, err
	}
	if gid >= 0 {
		if err := os.Chown(path, -1, gid); err != nil {
			ln.Close()
			return nil, err
		}
	}
	return ln, nil
}

// Serve accepts sessions on ln until ln or the host is closed.
func (h *Host) Serve(ln net.Listener) error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		ln.Close()
		return net.ErrClosed
	}
	h.lns = append(h.lns, ln)
	h.mu.Unlock()
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			c.Close()
			return nil
		}
		h.conns[c] = struct{}{}
		h.wg.Add(1)
		h.mu.Unlock()
		go func() {
			defer h.wg.Done()
			if err := h.session(c); err != nil {
				log.Printf("screen: session: %v", err)
			}
			h.mu.Lock()
			delete(h.conns, c)
			h.mu.Unlock()
		}()
	}
}

// Close stops listening, ends every session and waits for their cleanup.
func (h *Host) Close() error {
	h.mu.Lock()
	h.closed = true
	for _, ln := range h.lns {
		ln.Close()
	}
	h.lns = nil
	for c := range h.conns {
		c.Close()
	}
	h.mu.Unlock()
	h.wg.Wait()
	return nil
}

func respond(conn net.Conn, reason string) {
	conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	screenproto.WriteResponse(conn, reason)
	conn.SetWriteDeadline(time.Time{})
}

// session serves one connection of the hub, from the request to the end
// of the RFB stream.
func (h *Host) session(conn net.Conn) error {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(requestTimeout))
	r := bufio.NewReader(conn)
	req, err := screenproto.ReadRequest(r)
	conn.SetReadDeadline(time.Time{})
	if errors.Is(err, io.EOF) {
		// Closed before a whole request, usually the hub checking that we
		// answer: nobody to answer.
		return nil
	}
	if err != nil {
		respond(conn, screenproto.ReasonInvalid)
		return err
	}
	if req.Control != "" {
		return h.control(conn, r, req)
	}
	if h.cfg.Browser == "" || h.cfg.XServer == "" {
		respond(conn, screenproto.ReasonUnavailable)
		return errors.New(screenproto.ReasonUnavailable)
	}
	uid, ok := h.uids.take()
	if !ok {
		respond(conn, screenproto.ReasonBusy)
		return nil
	}
	s := &session{h: h, uid: uid, dir: filepath.Join(h.cfg.WorkDir, strconv.Itoa(uid))}
	defer s.cleanup()

	rfb, err := s.start(req)
	if err != nil {
		respond(conn, screenproto.ReasonStart)
		return fmt.Errorf("uid %d: %w", uid, err)
	}
	s.token = req.Token
	h.mu.Lock()
	h.live[s.token] = s
	h.mu.Unlock()
	conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	screenproto.WriteReady(conn, screenproto.FeatureControl)
	conn.SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	s.closers = append(s.closers, closerFunc(func() error { cancel(); return nil }))
	go watchMemory(ctx, h.cfg.ProcRoot, uid, h.cfg.MemoryLimit, h.cfg.MemoryEvery, func() { conn.Close() })
	// The browser quitting (its last tab closed) ends the session: its
	// channel closes with it.
	if s.browser != nil {
		go func() {
			select {
			case <-s.browser.c.done:
				conn.Close()
			case <-ctx.Done():
			}
		}()
	}

	done := make(chan struct{}, 2)
	go func() { io.Copy(rfb, r); done <- struct{}{} }()
	go func() { io.Copy(conn, rfb); done <- struct{}{} }()
	<-done
	return nil
}

// control serves the control channel of the running session of token;
// an unknown token is refused.
func (h *Host) control(conn net.Conn, r *bufio.Reader, req screenproto.Request) error {
	h.mu.Lock()
	s := h.live[req.Control]
	h.mu.Unlock()
	if s == nil || s.browser == nil {
		respond(conn, screenproto.ReasonInvalid)
		return nil
	}
	conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	err := screenproto.WriteReady(conn, screenproto.FeatureLongURL, screenproto.FeatureAuth, screenproto.FeatureAuthRelease)
	conn.SetWriteDeadline(time.Time{})
	if err != nil {
		return nil
	}
	s.browser.serve(conn, r, req.LongURL)
	return nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// session is what a session started, undone by cleanup.
type session struct {
	h       *Host
	uid     int
	dir     string
	token   string
	procs   []Process
	closers []io.Closer
	browser *browser
}

// start prepares the directory, the relay, the X server and the browser,
// and returns the RFB connection.
func (s *session) start(req screenproto.Request) (net.Conn, error) {
	cfg := s.h.cfg
	// Leftovers of a session of the same uid that a crash did not clean.
	cfg.Exec.KillUID(s.uid)
	if cfg.X11Tmp != "" {
		sweepX11(cfg.X11Tmp, s.uid)
	}
	if err := os.RemoveAll(s.dir); err != nil {
		return nil, err
	}
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return nil, err
	}
	if err := cfg.Chown(s.dir, s.uid, s.uid); err != nil {
		return nil, err
	}
	xauth := filepath.Join(s.dir, "Xauthority")
	if err := writeXauthority(xauth); err != nil {
		return nil, err
	}
	if err := cfg.Chown(xauth, s.uid, s.uid); err != nil {
		return nil, err
	}

	rl, err := listenRelay(req.Token, cfg.Proxy, cfg.ProcRoot, s.uid)
	if err != nil {
		return nil, err
	}
	s.closers = append(s.closers, rl)

	rfb, display, err := s.startX(req, xauth)
	if err != nil {
		return nil, err
	}
	s.closers = append(s.closers, rfb)
	if err := s.startBrowser(req, display, xauth, rl.Addr()); err != nil {
		return nil, err
	}
	return rfb, nil
}

// startX starts the X server, without TCP listening or RFB
// authentication: the only RFB access is the socket of the directory
// (0600, the session's uid), read here by root. X clients need the
// session's cookie: another session cannot reach this display.
func (s *session) startX(req screenproto.Request, xauth string) (net.Conn, string, error) {
	socket := filepath.Join(s.dir, "rfb.sock")
	rd, wr, err := os.Pipe()
	if err != nil {
		return nil, "", err
	}
	defer rd.Close()
	p, err := s.h.cfg.Exec.Start(Command{Path: s.h.cfg.XServer, Args: []string{
		"-displayfd", "3", "-auth", xauth,
		"-rfbunixpath", socket, "-rfbunixmode", "0600", "-rfbport", "-1",
		"-SecurityTypes", "None",
		"-geometry", strconv.Itoa(req.Width) + "x" + strconv.Itoa(req.Height), "-depth", "24",
		"-nolisten", "tcp", "-AlwaysShared=0", "-NeverShared=1",
		"-AcceptSetDesktopSize=0", "-SendCutText=0", "-AcceptCutText=0"},
		Env: environment(s.dir, "", xauth), UID: s.uid, GID: s.uid, ExtraFiles: []*os.File{wr}})
	wr.Close()
	if err != nil {
		return nil, "", err
	}
	s.procs = append(s.procs, p)

	rd.SetReadDeadline(time.Now().Add(screenTimeout))
	line, err := bufio.NewReader(rd).ReadString('\n')
	if err != nil {
		return nil, "", fmt.Errorf("%s: no display: %w", filepath.Base(s.h.cfg.XServer), err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 0 {
		return nil, "", fmt.Errorf("%s: display %q", filepath.Base(s.h.cfg.XServer), line)
	}
	limit := time.Now().Add(screenTimeout)
	for {
		rfb, err := net.Dial("unix", socket)
		if err == nil {
			return rfb, ":" + strconv.Itoa(n), nil
		}
		if time.Now().After(limit) {
			return nil, "", fmt.Errorf("%s: RFB socket: %w", filepath.Base(s.h.cfg.XServer), err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startBrowser opens the page full screen with the options of the box's
// screen (internal/agent/ecran): fresh profile, every request through the
// session's relay, loopback included. The sandbox stays on.
func (s *session) startBrowser(req screenproto.Request, display, xauth, relay string) error {
	logFile, err := os.OpenFile(filepath.Join(s.dir, "browser.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	var w io.Writer
	if err == nil {
		defer logFile.Close()
		w = logFile
	}
	if err := s.writePreferences(); err != nil {
		return err
	}
	// The DevTools pipe: the browser reads its descriptor 3, writes its 4.
	toR, toW, err := os.Pipe()
	if err != nil {
		return err
	}
	fromR, fromW, err := os.Pipe()
	if err != nil {
		toR.Close()
		toW.Close()
		return err
	}
	p, err := s.h.cfg.Exec.Start(Command{Path: s.h.cfg.Browser, Args: []string{
		"--user-data-dir=" + filepath.Join(s.dir, "profile"),
		"--remote-debugging-pipe",
		"--proxy-server=http://" + relay, "--proxy-bypass-list=<-loopback>",
		"--no-first-run", "--no-default-browser-check", "--disable-sync", "--disable-extensions",
		"--disable-background-networking", "--disable-component-update", "--disable-domain-reliability",
		"--disable-default-apps", "--no-pings", "--password-store=basic", "--disable-gpu",
		"--disable-dev-shm-usage", "--renderer-process-limit=2",
		"--disable-features=Translate,MediaRouter,OptimizationHints,PasswordManagerOnboarding,AutofillServerCommunication",
		// Devices have self-signed certificates: no warning screen to click
		// through at each opening (disposable profile).
		"--ignore-certificate-errors",
		"--window-position=0,0", "--window-size=" + strconv.Itoa(req.Width) + "," + strconv.Itoa(req.Height),
		"--kiosk", req.URL},
		Env: environment(s.dir, display, xauth), UID: s.uid, GID: s.uid, Log: w, ExtraFiles: []*os.File{toR, fromW}})
	toR.Close()
	fromW.Close()
	if err != nil {
		toW.Close()
		fromR.Close()
		return err
	}
	s.procs = append(s.procs, p)
	s.browser = newBrowser(newCDP(toW, fromR))
	s.closers = append(s.closers, closerFunc(func() error { s.browser.close(); return nil }))
	return nil
}

// preferences of the session's profile: no password manager nor autofill,
// whatever a page asks (the image's managed policy says so too).
const preferences = `{"credentials_enable_service":false,"profile":{"password_manager_enabled":false},` +
	`"autofill":{"profile_enabled":false,"credit_card_enabled":false}}`

// writePreferences writes the profile's preferences before the browser
// creates it, owned by the session.
func (s *session) writePreferences() error {
	profile := filepath.Join(s.dir, "profile")
	def := filepath.Join(profile, "Default")
	if err := os.MkdirAll(def, 0o700); err != nil {
		return err
	}
	file := filepath.Join(def, "Preferences")
	if err := os.WriteFile(file, []byte(preferences), 0o600); err != nil {
		return err
	}
	for _, p := range []string{profile, def, file} {
		if err := s.h.cfg.Chown(p, s.uid, s.uid); err != nil {
			return err
		}
	}
	return nil
}

// cleanup kills and throws away everything the session started, then
// gives its uid back.
func (s *session) cleanup() {
	if s.token != "" {
		s.h.mu.Lock()
		delete(s.h.live, s.token)
		s.h.mu.Unlock()
	}
	for i := len(s.closers) - 1; i >= 0; i-- {
		s.closers[i].Close()
	}
	for _, p := range s.procs {
		p.Kill()
	}
	s.h.cfg.Exec.KillUID(s.uid)
	if s.h.cfg.X11Tmp != "" {
		sweepX11(s.h.cfg.X11Tmp, s.uid)
	}
	if err := os.RemoveAll(s.dir); err != nil {
		log.Printf("screen: %s: %v", s.dir, err)
	}
	s.h.uids.put(s.uid)
}

// environment: nothing from the supervisor, a disposable HOME and TMPDIR
// (Chromium leaves a scoped directory in TMPDIR: in /tmp, it would outlive
// the session).
func environment(dir, display, xauth string) []string {
	e := []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "XDG_RUNTIME_DIR=" + dir,
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"), "XDG_CACHE_HOME=" + filepath.Join(dir, "cache"),
		"XAUTHORITY=" + xauth}
	if display != "" {
		e = append(e, "DISPLAY="+display)
	}
	return e
}

// writeXauthority writes a fresh MIT-MAGIC-COOKIE-1 for any display
// (FamilyWild, no address, no display number), 0600.
func writeXauthority(path string) error {
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		return err
	}
	var b []byte
	b = binary.BigEndian.AppendUint16(b, 0xffff)
	for _, field := range [][]byte{nil, nil, []byte("MIT-MAGIC-COOKIE-1"), cookie} {
		b = binary.BigEndian.AppendUint16(b, uint16(len(field)))
		b = append(b, field...)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// sweepX11 removes the locks and display sockets that uid's X server left
// in tmp when killed: /tmp is sticky, another uid could not reclaim them.
func sweepX11(tmp string, uid int) {
	locks, _ := filepath.Glob(filepath.Join(tmp, ".X*-lock"))
	sockets, _ := filepath.Glob(filepath.Join(tmp, ".X11-unix", "X*"))
	for _, p := range append(locks, sockets...) {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) == uid {
			os.Remove(p)
		}
	}
}

// uidPool hands out the session uids.
type uidPool struct {
	mu   sync.Mutex
	free []int
}

func newUIDPool(first, n int) *uidPool {
	p := &uidPool{}
	for i := n - 1; i >= 0; i-- {
		p.free = append(p.free, first+i)
	}
	return p
}

// take returns a free uid, or false when all are taken (busy).
func (p *uidPool) take() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.free) == 0 {
		return 0, false
	}
	uid := p.free[len(p.free)-1]
	p.free = p.free[:len(p.free)-1]
	return uid, true
}

func (p *uidPool) put(uid int) {
	p.mu.Lock()
	p.free = append(p.free, uid)
	p.mu.Unlock()
}
