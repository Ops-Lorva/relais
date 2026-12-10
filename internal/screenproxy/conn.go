package screenproxy

import (
	"bufio"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fluxConn presents a tcp stream of a box as a net.Conn, for the
// transport and the CONNECT tunnel. Deadlines have no effect: the stream
// ends when either end closes it, or with its session.
type fluxConn struct {
	agentproto.Flux
	remote  net.Addr
	onClose func()
	once    sync.Once
}

// streamAddr names a target that is not an address:port.
type streamAddr string

func (a streamAddr) Network() string { return "tcp" }
func (a streamAddr) String() string  { return string(a) }

// newFluxConn wraps f, opened to target; onClose (may be nil) runs once,
// at the first Close.
func newFluxConn(f agentproto.Flux, target string, onClose func()) *fluxConn {
	var remote net.Addr = streamAddr(target)
	if ap, err := netip.ParseAddrPort(target); err == nil {
		remote = net.TCPAddrFromAddrPort(ap)
	}
	return &fluxConn{Flux: f, remote: remote, onClose: onClose}
}

func (c *fluxConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Flux.Close()
		if c.onClose != nil {
			c.onClose()
		}
	})
	return err
}

func (c *fluxConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *fluxConn) RemoteAddr() net.Addr             { return c.remote }
func (c *fluxConn) SetDeadline(time.Time) error      { return nil }
func (c *fluxConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fluxConn) SetWriteDeadline(time.Time) error { return nil }

// browserConn is a proxy.sock connection after its token line: reads go
// through the reader that holds what followed the line; Close runs
// onClose once.
type browserConn struct {
	net.Conn
	r       *bufio.Reader
	onClose func()
	once    sync.Once
}

func (c *browserConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (c *browserConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		if c.onClose != nil {
			c.onClose()
		}
	})
	return err
}
