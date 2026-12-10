// Package tunnel serves the hub's WireGuard tunnel, in user space:
// wireguard-go on a gVisor network stack, in process, without privilege.
// The boxes reach /agent/v1 through the tunnel, at the .1 address of the
// tunnel network. Without RELAIS_WG_ENDPOINT, the tunnel stays inactive,
// opens no socket and the boxes go through the public URL.
package tunnel

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// ErrInactif is returned by the operations of an inactive tunnel.
var ErrInactif = errors.New("tunnel: inactif")

// Keys of the reglages table.
const (
	cleReseau       = "tunnel_reseau"
	cleReseauAncien = "tunnel_reseau_ancien"
	cleVersion      = "tunnel_version"
	cleClePrivee    = "wg_cle_privee" // sealed
)

// Tunnel is the hub's WireGuard server; it implements app.Tunnel.
type Tunnel struct {
	d *app.Deps

	mu       sync.Mutex
	actif    bool
	dev      *device.Device
	pile     *pile
	cle      *ecdh.PrivateKey
	port     int                 // effective listening UDP port
	pairs    map[int64]pairDuHub // box → declared peer
	fini     chan struct{}       // closed when the started tunnel is stopped
	crochets sync.Once
	renum    sync.Mutex // one renumbering at a time
}

var _ app.Tunnel = (*Tunnel)(nil)

// New returns the hub's tunnel, configured from d.Cfg and the settings.
func New(d *app.Deps) (*Tunnel, error) {
	return &Tunnel{d: d, pairs: map[int64]pairDuHub{}}, nil
}

type cleViaTunnel struct{}

// ViaTunnel says whether the request whose context is ctx arrived through
// the tunnel. Its RemoteAddr is then the peer's tunnel IP, never an
// X-Forwarded-For.
func ViaTunnel(ctx context.Context) bool {
	v, _ := ctx.Value(cleViaTunnel{}).(bool)
	return v
}

// SourceAdmise reads the address of distante (RemoteAddr) and says
// whether it is admitted for the box with tunnel IP ip, or target during
// a renumbering. Outside the tunnel, any address is; through the tunnel,
// RemoteAddr is the peer's tunnel IP, which must be that of the box.
func SourceAdmise(ctx context.Context, distante, ip, cible string) (netip.Addr, bool) {
	var adresse netip.Addr
	if ap, err := netip.ParseAddrPort(distante); err == nil {
		adresse = ap.Addr().Unmap()
	}
	if !ViaTunnel(ctx) {
		return adresse, true
	}
	return adresse, adresse.IsValid() && (adresse.String() == ip || adresse.String() == cible)
}

// AvecViaTunnel marks ctx as that of a request arrived through the tunnel.
func AvecViaTunnel(ctx context.Context) context.Context {
	return context.WithValue(ctx, cleViaTunnel{}, true)
}

// Demarrer brings up the tunnel and serves agents on it (the /agent/v1
// handler) in the background until the end of ctx. Without a configured
// tunnel, does nothing; an error says the configured tunnel could not
// come up.
func (t *Tunnel) Demarrer(ctx context.Context, agents http.Handler) error {
	if t.d.Cfg.WGEndpoint == "" {
		return nil
	}
	_, portTexte, err := net.SplitHostPort(t.d.Cfg.EcouteAgents)
	if err != nil {
		return fmt.Errorf("RELAIS_AGENT_LISTEN=%q : %w", t.d.Cfg.EcouteAgents, err)
	}
	portAgents, err := strconv.ParseUint(portTexte, 10, 16)
	if err != nil {
		return fmt.Errorf("RELAIS_AGENT_LISTEN=%q : port invalide", t.d.Cfg.EcouteAgents)
	}
	cle, err := t.cleHub(ctx)
	if err != nil {
		return err
	}
	courant, ancien, err := t.Reseaux(ctx)
	if err != nil {
		return err
	}

	p, err := nouvellePile()
	if err != nil {
		return err
	}
	for _, r := range []*netip.Prefix{&courant, ancien} {
		if r == nil {
			continue
		}
		if err := p.ajouterAdresse(adresseHub(*r)); err != nil {
			p.Close()
			return err
		}
	}
	dev := device.NewDevice(p, conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, "tunnel: "))
	if err := dev.IpcSet(fmt.Sprintf("private_key=%x\nlisten_port=%d\n", cle.Bytes(), t.d.Cfg.WGPort)); err != nil {
		dev.Close()
		return err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return err
	}
	port, err := portEcoute(dev)
	if err != nil {
		dev.Close()
		return err
	}
	ecoute, err := p.ecouter(uint16(portAgents))
	if err != nil {
		dev.Close()
		return fmt.Errorf("tunnel: écoute %d : %w", portAgents, err)
	}

	t.mu.Lock()
	t.actif, t.dev, t.pile, t.cle, t.port = true, dev, p, cle, port
	t.pairs = map[int64]pairDuHub{}
	t.fini = make(chan struct{})
	fini := t.fini
	t.mu.Unlock()

	if err := t.chargerPairs(ctx); err != nil {
		t.arreter()
		ecoute.Close()
		close(fini)
		return err
	}

	srv := &http.Server{
		Handler:           agents,
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return AvecViaTunnel(ctx)
		},
	}
	go srv.Serve(ecoute)
	go func() {
		<-ctx.Done()
		srv.Close()
		t.arreter()
		close(fini)
	}()
	t.brancherCrochets()
	log.Printf("tunnel: WireGuard sur UDP %d, agents sur %s:%d", port, adresseHub(courant), portAgents)
	return nil
}

// arreter closes the device and the stack.
func (t *Tunnel) arreter() {
	t.mu.Lock()
	dev := t.dev
	t.actif, t.dev, t.pile, t.port = false, nil, nil, 0
	t.mu.Unlock()
	if dev != nil {
		dev.Close()
	}
}

// attendreArret waits for the end of a started tunnel whose context is done.
func (t *Tunnel) attendreArret() {
	t.mu.Lock()
	fini := t.fini
	t.mu.Unlock()
	if fini != nil {
		<-fini
	}
}

// Actif says whether the tunnel is configured and started.
func (t *Tunnel) Actif() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.actif
}

// ClePublique returns the hub's WireGuard public key (base64), empty as
// long as the tunnel is not started.
func (t *Tunnel) ClePublique() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cle == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(t.cle.PublicKey().Bytes())
}

// portUDP returns the effective listening UDP port, 0 if the tunnel is
// inactive.
func (t *Tunnel) portUDP() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.port
}

// portEcoute reads the device's effective UDP port (RELAIS_WG_PORT, or
// the one drawn by the system for 0).
func portEcoute(dev *device.Device) (int, error) {
	conf, err := dev.IpcGet()
	if err != nil {
		return 0, err
	}
	s := bufio.NewScanner(strings.NewReader(conf))
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), "listen_port="); ok {
			return strconv.Atoi(v)
		}
	}
	return 0, errors.New("tunnel: port d'écoute inconnu")
}

// cleHub reads the hub's private key, or creates it, sealed, at first
// startup. Creating the key changes the boxes' configuration: the tunnel
// version is incremented.
func (t *Tunnel) cleHub(ctx context.Context) (*ecdh.PrivateKey, error) {
	scellee, _, err := store.LireReglage(ctx, t.d.DB, cleClePrivee)
	if err != nil {
		return nil, err
	}
	if scellee == nil {
		cle, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		s, err := t.d.Cles.Sceller(cle.Bytes())
		if err != nil {
			return nil, err
		}
		tx, err := t.d.DB.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 1) ON CONFLICT (cle) DO NOTHING`, cleClePrivee, s)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			if _, err := incrementerVersion(ctx, tx); err != nil {
				return nil, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		if scellee, _, err = store.LireReglage(ctx, t.d.DB, cleClePrivee); err != nil {
			return nil, err
		}
	}
	brute, err := t.d.Cles.Ouvrir(scellee)
	if err != nil {
		return nil, fmt.Errorf("tunnel: clé privée du hub : %w", err)
	}
	return ecdh.X25519().NewPrivateKey(brute)
}

// ConfigBoitier returns the tunnel configuration to hand over to the box:
// its target address during a renumbering, otherwise its address.
func (t *Tunnel) ConfigBoitier(ctx context.Context, boitierID int64) (agentproto.Tunnel, error) {
	if !t.Actif() {
		return agentproto.Tunnel{}, ErrInactif
	}
	var ip, cible *string
	err := t.d.DB.QueryRowContext(ctx, `SELECT ip_tunnel, ip_tunnel_cible FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&ip, &cible)
	if err != nil {
		return agentproto.Tunnel{}, err
	}
	texte := ""
	switch {
	case cible != nil && *cible != "":
		texte = *cible
	case ip != nil:
		texte = *ip
	}
	a, err := netip.ParseAddr(texte)
	if err != nil {
		return agentproto.Tunnel{}, fmt.Errorf("tunnel: boîtier %d sans adresse de tunnel", boitierID)
	}
	courant, ancien, err := t.Reseaux(ctx)
	if err != nil {
		return agentproto.Tunnel{}, err
	}
	reseau := courant
	if !courant.Contains(a) && ancien != nil && ancien.Contains(a) {
		reseau = *ancien
	}
	version, err := lireVersion(ctx, t.d.DB)
	if err != nil {
		return agentproto.Tunnel{}, err
	}
	hote, portTexte, _ := net.SplitHostPort(t.d.Cfg.WGEndpoint)
	port, _ := strconv.Atoi(portTexte)
	_, portAgents, _ := net.SplitHostPort(t.d.Cfg.EcouteAgents)
	return agentproto.Tunnel{
		Version: version,
		IP:      a.String(),
		Reseau:  reseau.String(),
		WireGuard: agentproto.ConfigWG{
			ClePublique:   t.ClePublique(),
			PointAcces:    hote,
			Port:          port,
			IPsAutorisees: []string{reseau.String()},
		},
		URLAgent:   "http://" + net.JoinHostPort(adresseHub(reseau).String(), portAgents) + "/agent/v1",
		URLSecours: t.d.Cfg.URLAgent,
	}, nil
}
