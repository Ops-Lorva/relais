// Package screenproxy is the hub's end of proxy.sock: the only way out of
// the browsers of relais-screen. Each connection starts with the token of
// a web screen session; the token is bound to one box, and every host the
// browser asks for (plain http or CONNECT) must pass
// agentproto.HoteWebPermis, then is reached through a tcp stream opened on
// that box and on no other. See internal/screenproto and
// docs/web-screen-hub.md.
package screenproxy

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// Opener opens a stream on a box: the hub's gateway (app.Agents) is one.
type Opener interface {
	OuvrirFlux(ctx context.Context, boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error)
}

// Proxy serves proxy.sock for the sessions it opened.
type Proxy struct {
	open Opener

	mu       sync.Mutex
	sessions map[string]*Session
	lns      []net.Listener
	closed   bool
}

// New returns a proxy whose streams are opened by open.
func New(open Opener) *Proxy {
	return &Proxy{open: open, sessions: map[string]*Session{}}
}

// Listen listens on the Unix socket path, 0660, group gid (unchanged if
// gid < 0). A socket left by a previous hub, which nobody answers on
// any more, is replaced.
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

// Serve accepts proxy.sock connections on ln until ln or the proxy is
// closed.
func (p *Proxy) Serve(ln net.Listener) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		ln.Close()
		return net.ErrClosed
	}
	p.lns = append(p.lns, ln)
	p.mu.Unlock()
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go p.handle(c)
	}
}

// handle reads the token line and hands the connection to its session;
// an unknown token closes it.
func (p *Proxy) handle(c net.Conn) {
	c.SetReadDeadline(time.Now().Add(headerTimeout))
	r := bufio.NewReader(c)
	token, err := screenproto.ReadTokenLine(r)
	c.SetReadDeadline(time.Time{})
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	s := p.sessions[token]
	p.mu.Unlock()
	if s == nil {
		c.Close()
		return
	}
	s.serve(c, r)
}

// Open starts the session of a web screen on box: its token is what
// relais-screen must put at the head of its connections.
func (p *Proxy) Open(box int64) (*Session, error) {
	return p.start(box, nil)
}

// errNoHost: OpenOnly needs at least one host.
var errNoHost = errors.New("screenproxy: no host to bind the session to")

// OpenOnly starts a session of box bound to hosts: its browser reaches
// them and nothing else, whatever the page asks for (an account without
// web.libre opens a declared address, not the whole site network).
func (p *Proxy) OpenOnly(box int64, hosts []netip.AddrPort) (*Session, error) {
	if len(hosts) == 0 {
		return nil, errNoHost
	}
	only := make(map[netip.AddrPort]bool, len(hosts))
	for _, h := range hosts {
		only[netip.AddrPortFrom(h.Addr().Unmap(), h.Port())] = true
	}
	return p.start(box, only)
}

func (p *Proxy) start(box int64, only map[netip.AddrPort]bool) (*Session, error) {
	token, err := screenproto.NewToken()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, net.ErrClosed
	}
	s := newSession(p, box, token)
	s.only = only
	p.sessions[token] = s
	return s, nil
}

func (p *Proxy) forget(s *Session) {
	p.mu.Lock()
	if p.sessions[s.token] == s {
		delete(p.sessions, s.token)
	}
	p.mu.Unlock()
}

// Close stops listening and closes every session.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	lns := p.lns
	p.lns = nil
	sessions := make([]*Session, 0, len(p.sessions))
	for _, s := range p.sessions {
		sessions = append(sessions, s)
	}
	p.mu.Unlock()
	for _, ln := range lns {
		ln.Close()
	}
	for _, s := range sessions {
		s.Close()
	}
	return nil
}
