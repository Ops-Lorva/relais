package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// The box's WireGuard interface.
const (
	NomInterface    = "relais0"
	MTUTunnel       = 1380
	KeepaliveTunnel = 25 * time.Second

	// delaiHandshake: without a handshake for this long, UDP does not get
	// through.
	delaiHandshake = 3 * time.Minute
	// periodeRessai: after a configuration failure, delay before retrying the
	// tunnel.
	periodeRessai = 5 * time.Minute
	periodeVerif  = 30 * time.Second
)

// Causes of an inactive tunnel, reported in etat.tunnel.cause.
const (
	CauseUDPBloque = "udp_bloque"
	CauseNoyau     = "noyau"
	CauseConfig    = "config"
)

// ErrNoyau: the kernel has no WireGuard (module missing).
var ErrNoyau = errors.New("agent: WireGuard absent du noyau")

// ErrPointAcces: the hub's endpoint does not resolve (site DNS silent);
// nothing was touched on the interface.
var ErrPointAcces = errors.New("point d'accès")

// ConfigInterface is the complete configuration of the WireGuard
// interface.
type ConfigInterface struct {
	Nom       string
	ClePrivee string       // base64
	Adresse   netip.Prefix // IP of the box, length of the tunnel network
	MTU       int
	Pair      ConfigPair
}

// ConfigPair is the interface's single peer: the hub.
type ConfigPair struct {
	ClePublique   string
	PointAcces    string // host:port, resolved at each configuration
	IPsAutorisees []netip.Prefix
	Keepalive     time.Duration
}

// LienWG configures and reads the WireGuard interface: the kernel in
// production, a fake in tests.
type LienWG interface {
	// Configurer sets cfg in full (interface created if needed); idempotent.
	Configurer(cfg ConfigInterface) error
	Etat() (agentproto.EtatTunnel, error)
}

// Tunnel follows the box's tunnel to the hub: configuration received,
// interface, cause of an inactive tunnel, hub URL to try.
type Tunnel struct {
	dossier string
	lien    LienWG
	e       *agentclient.EtatLocal

	maintenant func() time.Time

	mu          sync.Mutex
	pose        bool   // last configuration set without error
	cause       string // "" | CauseUDPBloque | CauseNoyau | CauseConfig
	configureLe time.Time
	// aAcquitter is the last tunnel.ok acknowledgement, resent at the next
	// connection: the new address may cut the connection before it goes out.
	aAcquitter *agentproto.TunnelOK
}

// NouveauTunnel returns the tunnel described by e.Tunnel, without
// configuring anything: see Monter. dossier contains agent.json.
func NouveauTunnel(dossier string, lien LienWG, e *agentclient.EtatLocal) *Tunnel {
	return &Tunnel{dossier: dossier, lien: lien, e: e, maintenant: time.Now}
}

// configuration validates m and derives the interface configuration from it.
func (t *Tunnel) configuration(m agentproto.Tunnel) (ConfigInterface, error) {
	ip, err := netip.ParseAddr(m.IP)
	if err != nil {
		return ConfigInterface{}, fmt.Errorf("tunnel : ip %q : %w", m.IP, err)
	}
	reseau, err := netip.ParsePrefix(m.Reseau)
	if err != nil || reseau.Masked() != reseau || !reseau.Contains(ip) {
		return ConfigInterface{}, fmt.Errorf("tunnel : réseau %q invalide pour %s", m.Reseau, ip)
	}
	wg := m.WireGuard
	if wg.ClePublique == "" || wg.PointAcces == "" || wg.Port <= 0 || wg.Port > 65535 {
		return ConfigInterface{}, errors.New("tunnel : pair WireGuard incomplet")
	}
	if m.URLAgent == "" {
		return ConfigInterface{}, errors.New("tunnel : url_agent manquante")
	}
	agentclient.VerrouEtat.Lock()
	cle := t.e.CleWGPrivee
	agentclient.VerrouEtat.Unlock()
	return ConfigInterface{
		Nom: NomInterface, ClePrivee: cle, Adresse: netip.PrefixFrom(ip, reseau.Bits()), MTU: MTUTunnel,
		Pair: ConfigPair{
			ClePublique: wg.ClePublique, PointAcces: net.JoinHostPort(wg.PointAcces, strconv.Itoa(wg.Port)),
			IPsAutorisees: []netip.Prefix{reseau}, Keepalive: KeepaliveTunnel,
		},
	}, nil
}

// Appliquer records configuration m in agent.json then configures the
// interface. A valid configuration stays recorded even if the interface
// does not come up: it will be retried. Idempotent.
func (t *Tunnel) Appliquer(m agentproto.Tunnel) error {
	cfg, err := t.configuration(m)
	if err != nil {
		return err
	}
	agentclient.VerrouEtat.Lock()
	t.e.Tunnel = &m
	if m.URLSecours != "" {
		t.e.URLSecours = m.URLSecours
	}
	err = agentclient.EcrireEtat(filepath.Join(t.dossier, "agent.json"), *t.e)
	agentclient.VerrouEtat.Unlock()
	if err != nil {
		return err
	}
	return t.configurer(cfg)
}

// Monter configures the interface from agent.json, at service startup
// (the interface does not survive a reboot of the box).
func (t *Tunnel) Monter() error {
	agentclient.VerrouEtat.Lock()
	m := t.e.Tunnel
	agentclient.VerrouEtat.Unlock()
	if m == nil {
		return nil
	}
	cfg, err := t.configuration(*m)
	if err != nil {
		t.mu.Lock()
		t.pose, t.cause = false, CauseConfig
		t.mu.Unlock()
		return err
	}
	return t.configurer(cfg)
}

func (t *Tunnel) configurer(cfg ConfigInterface) error {
	err := t.lien.Configurer(cfg)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.configureLe = t.maintenant()
	switch {
	case err == nil:
		t.pose, t.cause = true, ""
	case errors.Is(err, ErrNoyau):
		t.pose, t.cause = false, CauseNoyau
	default:
		t.pose, t.cause = false, CauseConfig
	}
	return err
}

// Gerer handles the hub's tunnel message: applies the configuration,
// acknowledges it through envoyer and requests reconnection through the
// new URL. Applying a new address cuts the connection: the
// acknowledgement may be lost, so it is resent at the next connection
// (Reacquitter).
func (t *Tunnel) Gerer(m agentproto.Message, envoyer func(agentproto.Message) error) error {
	var tm agentproto.Tunnel
	if err := m.Lire(&tm); err != nil {
		return err
	}
	if err := t.Appliquer(tm); err != nil {
		return err
	}
	t.mu.Lock()
	t.aAcquitter = &agentproto.TunnelOK{Version: tm.Version, IP: tm.IP}
	t.mu.Unlock()
	if ok, err := agentproto.Nouveau(agentproto.TTunnelOK, agentproto.TunnelOK{Version: tm.Version, IP: tm.IP}); err == nil {
		envoyer(ok)
	}
	return agentclient.ErrReconnecter
}

// Reacquitter resends, at the connection that follows a configuration,
// its tunnel.ok acknowledgement; to be wired to
// agentclient.Client.SurConnecte. The hub ignores an acknowledgement
// already received.
func (t *Tunnel) Reacquitter(envoyer func(agentproto.Message) error) {
	t.mu.Lock()
	a := t.aAcquitter
	t.mu.Unlock()
	if a == nil {
		return
	}
	m, err := agentproto.Nouveau(agentproto.TTunnelOK, *a)
	if err != nil || envoyer(m) != nil {
		return
	}
	t.mu.Lock()
	if t.aAcquitter == a {
		t.aAcquitter = nil
	}
	t.mu.Unlock()
}

// URLs returns the hub's URLs in order of attempt: the tunnel's if it is
// configured, then the fallback. An http:// URL is only returned with the
// explicit option (agentclient.URLHubPermise), except the tunnel's when
// it targets an address of its network: WireGuard encrypts it.
func (t *Tunnel) URLs() []string {
	agentclient.VerrouEtat.Lock()
	var tunnel, reseau string
	if t.e.Tunnel != nil {
		tunnel, reseau = t.e.Tunnel.URLAgent, t.e.Tunnel.Reseau
	}
	secours := t.e.URLSecours
	if secours == "" {
		secours = t.e.URLAgent
	}
	httpAutorise := t.e.HTTPAutorise
	agentclient.VerrouEtat.Unlock()
	if tunnel != "" && !agentclient.URLHubPermise(tunnel, httpAutorise || dansReseau(tunnel, reseau)) {
		tunnel = ""
	}
	if secours != "" && !agentclient.URLHubPermise(secours, httpAutorise) {
		secours = ""
	}
	t.mu.Lock()
	pose := t.pose
	t.mu.Unlock()
	var urls []string
	if pose && tunnel != "" {
		urls = append(urls, tunnel)
	}
	if secours != "" && secours != tunnel {
		urls = append(urls, secours)
	}
	return urls
}

// dansReseau says whether u's host is an IP address of reseau.
func dansReseau(u, reseau string) bool {
	p, err := netip.ParsePrefix(reseau)
	if err != nil {
		return false
	}
	h, err := url.Parse(u)
	if err != nil {
		return false
	}
	a, err := netip.ParseAddr(h.Hostname())
	return err == nil && p.Contains(a.Unmap())
}

// Etat returns the tunnel state for etat.tunnel; nil without a
// configuration.
func (t *Tunnel) Etat() *agentproto.EtatTunnel {
	agentclient.VerrouEtat.Lock()
	configure := t.e.Tunnel != nil
	agentclient.VerrouEtat.Unlock()
	if !configure {
		return nil
	}
	t.mu.Lock()
	pose, cause := t.pose, t.cause
	t.mu.Unlock()
	if !pose {
		return &agentproto.EtatTunnel{Cause: cause}
	}
	et, err := t.lien.Etat()
	if err != nil {
		return &agentproto.EtatTunnel{Cause: CauseNoyau}
	}
	if cause != "" {
		et.Actif, et.Cause = false, cause
	}
	return &et
}

// Surveiller checks the tunnel every 30 s and signals each change of
// cause on changements.
func (t *Tunnel) Surveiller(ctx context.Context, changements chan<- struct{}) {
	tic := time.NewTicker(periodeVerif)
	defer tic.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tic.C:
			if t.verifier() {
				select {
				case changements <- struct{}{}:
				default:
				}
			}
		}
	}
}

// verifier retries a failed configuration every 5 min, and reconfigures
// (new resolution of the endpoint) a tunnel without a handshake for 3
// min. Returns true if the cause changed.
func (t *Tunnel) verifier() bool {
	agentclient.VerrouEtat.Lock()
	var m *agentproto.Tunnel
	if t.e.Tunnel != nil {
		copie := *t.e.Tunnel
		m = &copie
	}
	agentclient.VerrouEtat.Unlock()
	if m == nil {
		return false
	}
	t.mu.Lock()
	avant, pose, depuis := t.cause, t.pose, t.maintenant().Sub(t.configureLe)
	t.mu.Unlock()

	if !pose {
		if depuis < periodeRessai {
			return false
		}
		if err := t.Monter(); err != nil {
			log.Printf("tunnel : %v", err)
		}
		return t.causeActuelle() != avant
	}

	et, err := t.lien.Etat()
	if err != nil {
		log.Printf("tunnel : %v", err)
		return false
	}
	maintenant := t.maintenant()
	recent := et.Handshake != 0 && maintenant.Sub(time.Unix(et.Handshake, 0)) <= delaiHandshake
	switch {
	case recent:
		t.mu.Lock()
		if t.cause == CauseUDPBloque {
			t.cause = ""
		}
		t.mu.Unlock()
	case depuis > delaiHandshake:
		// The endpoint may have changed address: it is resolved again. If it does
		// not resolve, the interface keeps its configuration and stays set up:
		// its URL is still tried, the tunnel comes back with the site's network.
		err := t.Monter()
		if err != nil {
			log.Printf("tunnel : %v", err)
		}
		if err == nil || errors.Is(err, ErrPointAcces) {
			t.mu.Lock()
			t.pose, t.cause = true, CauseUDPBloque
			t.mu.Unlock()
		}
	}
	return t.causeActuelle() != avant
}

func (t *Tunnel) causeActuelle() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cause
}
