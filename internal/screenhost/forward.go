package screenhost

import (
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// relay is the browser's proxy inside relais-screen, on loopback, one per
// session: each connection of the session's uid is passed to the hub's
// proxy.sock behind the session's token. Any other uid is cut.
type relay struct {
	ln       net.Listener
	token    string
	proxy    string
	procRoot string
	uid      int

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

func listenRelay(token, proxy, procRoot string, uid int) (*relay, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &relay{ln: ln, token: token, proxy: proxy, procRoot: procRoot, uid: uid, conns: map[net.Conn]struct{}{}}
	go r.serve()
	return r, nil
}

// Addr is the address for --proxy-server.
func (r *relay) Addr() string { return r.ln.Addr().String() }

func (r *relay) serve() {
	for {
		c, err := r.ln.Accept()
		if err != nil {
			return
		}
		go r.handle(c)
	}
}

func (r *relay) track(c net.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		c.Close()
		return false
	}
	r.conns[c] = struct{}{}
	return true
}

func (r *relay) untrack(c net.Conn) {
	r.mu.Lock()
	delete(r.conns, c)
	r.mu.Unlock()
	c.Close()
}

func (r *relay) handle(c net.Conn) {
	if !r.track(c) {
		return
	}
	defer r.untrack(c)
	peer, local := c.RemoteAddr().(*net.TCPAddr), c.LocalAddr().(*net.TCPAddr)
	owner, err := PeerUID(r.procRoot, peer.AddrPort(), local.AddrPort())
	if err != nil || owner != r.uid {
		log.Printf("screen: relay of uid %d: connection from %s refused (uid %d, %v)", r.uid, peer, owner, err)
		return
	}
	p, err := net.DialTimeout("unix", r.proxy, 5*time.Second)
	if err != nil {
		log.Printf("screen: %s: %v", r.proxy, err)
		return
	}
	if !r.track(p) {
		return
	}
	defer r.untrack(p)
	if _, err := io.WriteString(p, screenproto.TokenLine(r.token)); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(p, c); done <- struct{}{} }()
	go func() { io.Copy(c, p); done <- struct{}{} }()
	<-done
}

// Close stops listening and cuts every connection.
func (r *relay) Close() error {
	r.mu.Lock()
	r.closed = true
	conns := make([]net.Conn, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	err := r.ln.Close()
	for _, c := range conns {
		c.Close()
	}
	return err
}
