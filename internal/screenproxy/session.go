package screenproxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

const (
	// openTimeout bounds the opening of a stream on the box.
	openTimeout = 15 * time.Second
	// headerTimeout bounds the reading of a request's headers.
	headerTimeout = 10 * time.Second
)

// agentRefusals are the texts, at the end of the gateway's error, of a
// box refusing a tcp stream to a target (agent.ErrCibleRefusee,
// agentproto.ErrLiteRefused); anything else means the device is not
// reached.
var agentRefusals = []string{"cible refusée", agentproto.ErrLiteRefused.Error()}

// hopHeaders are never passed on, in either direction.
var hopHeaders = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// dialError is the failure to reach a host; refused when the box refuses
// the host (403), otherwise the device is unreachable (502).
type dialError struct {
	refused bool
	err     error
}

func (e *dialError) Error() string { return e.err.Error() }
func (e *dialError) Unwrap() error { return e.err }

// Session is the proxy of one web screen: its token, its box, and every
// connection it carries.
type Session struct {
	p      *Proxy
	box    int64
	token  string
	ln     *connListener
	server *http.Server
	tr     *http.Transport

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

func newSession(p *Proxy, box int64, token string) *Session {
	s := &Session{p: p, box: box, token: token, ln: newConnListener(), conns: map[net.Conn]struct{}{}}
	s.tr = &http.Transport{Proxy: nil, DialContext: s.dial, ResponseHeaderTimeout: 60 * time.Second,
		MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second, DisableCompression: true}
	s.server = &http.Server{Handler: s, ReadHeaderTimeout: headerTimeout, ErrorLog: log.New(io.Discard, "", 0)}
	go s.server.Serve(s.ln)
	return s
}

// Token is the line relais-screen puts at the head of its connections.
func (s *Session) Token() string { return s.token }

// BoxID is the box every stream of the session is opened on.
func (s *Session) BoxID() int64 { return s.box }

// Close forgets the token and cuts every connection of the session.
func (s *Session) Close() error {
	s.p.forget(s)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	s.ln.Close()
	s.server.Close()
	s.tr.CloseIdleConnections()
	for _, c := range conns {
		c.Close()
	}
	return nil
}

// track registers c; false (c closed) if the session is closed.
func (s *Session) track(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		c.Close()
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *Session) untrack(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

// serve hands a browser connection to the session's HTTP server.
func (s *Session) serve(c net.Conn, r *bufio.Reader) {
	bc := &browserConn{Conn: c, r: r}
	bc.onClose = func() { s.untrack(bc) }
	if !s.track(bc) {
		return
	}
	if !s.ln.push(bc) {
		bc.Close()
	}
}

// dial is the session's only way out: a permitted host, on the session's
// box.
func (s *Session) dial(ctx context.Context, _, host string) (net.Conn, error) {
	ap, ok := agentproto.HoteWebPermis(host)
	if !ok {
		return nil, &dialError{err: &net.AddrError{Err: "host refused", Addr: host}}
	}
	target := agentproto.CibleAdresse(ap.Addr(), ap.Port())
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	f, err := s.p.open.OuvrirFlux(ctx, s.box, agentproto.OuvrirFlux{Type: agentproto.TypeTCP, Cible: target})
	cancel()
	if err != nil {
		refused := false
		for _, r := range agentRefusals {
			refused = refused || strings.HasSuffix(err.Error(), r)
		}
		return nil, &dialError{refused: refused, err: err}
	}
	var fc *fluxConn
	fc = newFluxConn(f, target, func() { s.untrack(fc) })
	if !s.track(fc) {
		return nil, &dialError{err: net.ErrClosed}
	}
	return fc, nil
}

// refuse answers a host the hub does not pass on: a name, loopback,
// link-local, multicast; nothing is resolved.
func refuse(w http.ResponseWriter) {
	forbidden(w, "Relais: address refused: a literal IP address is expected, names are not resolved.\n")
}

// refusedByBox answers a host the box refuses: its own addresses, or a
// public address for an agent that keeps to private ones.
func refusedByBox(w http.ResponseWriter) {
	forbidden(w, "Relais: address refused by the box.\n")
}

func forbidden(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	io.WriteString(w, text)
}

func unreachable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusBadGateway)
	io.WriteString(w, "Relais: device unreachable.\n")
}

// fail answers the failure to reach a host.
func fail(w http.ResponseWriter, err error) {
	var de *dialError
	if errors.As(err, &de) && de.refused {
		refusedByBox(w)
		return
	}
	unreachable(w)
}

// removeHop removes the hop-by-hop headers of h, including those named
// by its Connection header.
func removeHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, k := range strings.Split(v, ",") {
			if k = strings.TrimSpace(k); k != "" {
				h.Del(k)
			}
		}
	}
	for _, k := range hopHeaders {
		h.Del(k)
	}
}

func (s *Session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		s.tunnel(w, r)
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		refuse(w)
		return
	}
	host := r.URL.Host
	if r.URL.Port() == "" {
		host = net.JoinHostPort(r.URL.Hostname(), "80")
	}
	if _, ok := agentproto.HoteWebPermis(host); !ok {
		refuse(w)
		return
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	removeHop(out.Header)
	rep, err := s.tr.RoundTrip(out)
	if err != nil {
		fail(w, err)
		return
	}
	defer rep.Body.Close()
	removeHop(rep.Header)
	for k, v := range rep.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(rep.StatusCode)
	io.Copy(w, rep.Body)
}

// tunnel serves CONNECT (https, encrypted WebSocket): bytes as is.
func (s *Session) tunnel(w http.ResponseWriter, r *http.Request) {
	if _, ok := agentproto.HoteWebPermis(r.Host); !ok {
		refuse(w)
		return
	}
	far, err := s.dial(r.Context(), "tcp", r.Host)
	if err != nil {
		fail(w, err)
		return
	}
	defer far.Close()
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT", http.StatusInternalServerError)
		return
	}
	near, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer near.Close()
	near.SetDeadline(time.Time{})
	if _, err := io.WriteString(near, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(far, buf); done <- struct{}{} }()
	go func() { io.Copy(near, far); done <- struct{}{} }()
	<-done
}

// connListener hands the session's browser connections to its server.
type connListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newConnListener() *connListener {
	return &connListener{ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *connListener) push(c net.Conn) bool {
	select {
	case l.ch <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *connListener) Addr() net.Addr { return streamAddr("screen-session") }
