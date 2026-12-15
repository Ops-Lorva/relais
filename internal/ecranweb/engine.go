package ecranweb

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/screenproto"
	"github.com/Ops-Lorva/relais/internal/screenproxy"
)

// Engines of a web screen, in the detail of terminal.ouvert.
const (
	// engineHub: relais-screen, next to the hub, renders the page; the box
	// only relays tcp streams to the device.
	engineHub = "hub"
	// engineBox: the box renders the page (agentproto.TypeWeb).
	engineBox = "box"
)

const (
	// screenDial bounds the connection to screen.sock, and the probe of
	// the page.
	screenDial = 2 * time.Second
	// screenReady bounds the wait for relais-screen's answer: it starts an
	// X server and a browser.
	screenReady = 20 * time.Second
)

// onlineEvery: interval at which a screen of the hub's engine checks that
// its box is still online.
var onlineEvery = 5 * time.Second

// screenOpener opens the RFB stream of a web screen on a box.
type screenOpener interface {
	// engine names it (engineHub, engineBox).
	engine() string
	// open opens the screen of box on url (agentproto.CibleWeb form), of
	// width × height pixels; only, when not nil, the hosts its browser may
	// reach (an account without web.libre).
	open(ctx context.Context, box int64, url string, width, height int, only []netip.AddrPort) (io.ReadWriteCloser, error)
}

// screenError is a refusal of an engine, with the i18n key of its reason.
type screenError struct{ key string }

func (e screenError) Error() string { return "ecranweb: " + e.key }

// errScreenDown: relais-screen does not answer; a full box falls back to
// its own screen.
var errScreenDown = errors.New("ecranweb: relais-screen does not answer")

// screenReasons translates relais-screen's refusals. Busy means all its
// slots are taken, not this box: unavailable.
var screenReasons = map[string]string{
	screenproto.ReasonBusy:        "web.end.unavailable",
	screenproto.ReasonUnavailable: "web.end.unavailable",
	screenproto.ReasonStart:       "web.end.unavailable",
	screenproto.ReasonInvalid:     "web.end.refused",
}

// boxScreen is the box's engine, unchanged: a web stream on the box.
type boxScreen struct{ d *app.Deps }

func (boxScreen) engine() string { return engineBox }

// open: the box's browser stays within what the agent allows (only is not
// carried by the protocol).
func (b boxScreen) open(ctx context.Context, box int64, url string, width, height int, _ []netip.AddrPort) (io.ReadWriteCloser, error) {
	return b.d.Agents.OuvrirFlux(ctx, box, agentproto.OuvrirFlux{Type: agentproto.TypeWeb, Cible: url, Cols: width, Lignes: height})
}

// hubScreen is the hub's engine: a screen of relais-screen, whose browser
// reaches the devices through proxy, on the box of the session only. One
// screen per box, kept here: the box only sees tcp streams.
type hubScreen struct {
	socket string
	proxy  *screenproxy.Proxy

	mu   sync.Mutex
	busy map[int64]bool
}

func newHubScreen(socket string, proxy *screenproxy.Proxy) *hubScreen {
	return &hubScreen{socket: socket, proxy: proxy, busy: map[int64]bool{}}
}

// startHubScreen listens on d.Cfg.ScreenProxy and returns the hub's
// engine; nil, logged, if it cannot listen: the boxes keep their own
// screens.
func startHubScreen(d *app.Deps) *hubScreen {
	ln, err := screenproxy.Listen(d.Cfg.ScreenProxy, -1)
	if err != nil {
		log.Printf("ecranweb: %s: %v: web screens rendered by the boxes", d.Cfg.ScreenProxy, err)
		return nil
	}
	proxy := screenproxy.New(agentsOf{d})
	go proxy.Serve(ln)
	log.Printf("ecranweb: web screens rendered by %s", d.Cfg.ScreenSocket)
	return newHubScreen(d.Cfg.ScreenSocket, proxy)
}

// agentsOf reads d.Agents at each stream: the gateway is set after the
// routes are mounted.
type agentsOf struct{ d *app.Deps }

func (a agentsOf) OuvrirFlux(ctx context.Context, box int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	return a.d.Agents.OuvrirFlux(ctx, box, o)
}

func (*hubScreen) engine() string { return engineHub }

// available says whether relais-screen answers on its socket. The probe
// is closed before any request: relais-screen ignores it.
func (h *hubScreen) available(ctx context.Context) bool {
	var dl net.Dialer
	ctx, cancel := context.WithTimeout(ctx, screenDial)
	defer cancel()
	c, err := dl.DialContext(ctx, "unix", h.socket)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// relays says whether a box can serve the hub's engine: tcp streams to a
// device, announced by a lite box, from VersionAgentConnexions on a full
// one.
func relays(d *app.Deps, box int64, lite bool, version string) bool {
	if lite {
		return app.HasCapability(d.Agents.Capabilities(box), agentproto.CapTCP)
	}
	return !agentproto.AgentSansConnexions(version)
}

func (h *hubScreen) take(box int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy[box] {
		return false
	}
	h.busy[box] = true
	return true
}

func (h *hubScreen) release(box int64) {
	h.mu.Lock()
	delete(h.busy, box)
	h.mu.Unlock()
}

func (h *hubScreen) open(ctx context.Context, box int64, url string, width, height int, only []netip.AddrPort) (io.ReadWriteCloser, error) {
	if !h.take(box) {
		return nil, screenError{"web.end.busy"}
	}
	var s *screenproxy.Session
	var err error
	if only != nil {
		s, err = h.proxy.OpenOnly(box, only)
	} else {
		s, err = h.proxy.Open(box)
	}
	if err != nil {
		h.release(box)
		return nil, err
	}
	fail := func(err error) (io.ReadWriteCloser, error) {
		s.Close()
		h.release(box)
		return nil, err
	}
	var dl net.Dialer
	dctx, cancel := context.WithTimeout(ctx, screenDial)
	c, err := dl.DialContext(dctx, "unix", h.socket)
	cancel()
	if err != nil {
		return fail(errScreenDown)
	}
	c.SetDeadline(time.Now().Add(screenReady))
	r := bufio.NewReader(c)
	err = screenproto.WriteRequest(c, screenproto.Request{URL: url, Width: width, Height: height, Token: s.Token()})
	var features []string
	if err == nil {
		features, err = screenproto.ReadReady(r)
	}
	if err != nil {
		c.Close()
		if key, ok := screenReasons[err.Error()]; ok {
			return fail(screenError{key})
		}
		return fail(errScreenDown)
	}
	c.SetDeadline(time.Time{})
	st := &hubStream{Conn: c, r: r, end: func() { s.Close(); h.release(box) }}
	// The control channel is a plus: an older relais-screen, or one that
	// fails to give it, still serves the screen.
	if slices.Contains(features, screenproto.FeatureControl) {
		if st.nav, err = openNavigation(ctx, h.socket, s.Token()); err != nil {
			log.Printf("ecranweb: control of the screen of box %d: %v", box, err)
		}
	}
	return st, nil
}

// hubStream is the RFB stream of a screen of relais-screen; closing it
// ends the session of the proxy and frees the box.
type hubStream struct {
	net.Conn
	r    *bufio.Reader
	end  func()
	once sync.Once
	// nav: the control channel, nil without.
	nav *navigation
}

func (s *hubStream) Read(b []byte) (int, error) { return s.r.Read(b) }

func (s *hubStream) Close() error {
	if s.nav != nil {
		s.nav.close()
	}
	err := s.Conn.Close()
	s.once.Do(s.end)
	return err
}
