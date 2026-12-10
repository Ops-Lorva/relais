package agent

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/jsimonetti/rtnetlink/v2"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// LienNoyau configures the kernel's WireGuard interface (CAP_NET_ADMIN).
type LienNoyau struct {
	mu  sync.Mutex
	nom string
}

var _ LienWG = (*LienNoyau)(nil)

// NouveauLienNoyau returns the link to the kernel's relais0 interface.
func NouveauLienNoyau() *LienNoyau { return &LienNoyau{nom: NomInterface} }

// Configurer creates the interface if needed, sets MTU, address and peer,
// and brings it up. An existing interface is reset to cfg.
func (l *LienNoyau) Configurer(cfg ConfigInterface) error {
	l.mu.Lock()
	l.nom = cfg.Nom
	l.mu.Unlock()
	privee, err := wgtypes.ParseKey(cfg.ClePrivee)
	if err != nil {
		return fmt.Errorf("clé privée : %w", err)
	}
	publique, err := wgtypes.ParseKey(cfg.Pair.ClePublique)
	if err != nil {
		return fmt.Errorf("clé du hub : %w", err)
	}
	pointAcces, err := net.ResolveUDPAddr("udp", cfg.Pair.PointAcces)
	if err != nil {
		return fmt.Errorf("%w %s : %w", ErrPointAcces, cfg.Pair.PointAcces, err)
	}

	conn, err := rtnetlink.Dial(nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	index, err := l.interfaceWG(conn, cfg)
	if err != nil {
		return err
	}
	if err := l.adresse(conn, index, cfg.Adresse); err != nil {
		return err
	}

	wg, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer wg.Close()
	keepalive := cfg.Pair.Keepalive
	autorisees := make([]net.IPNet, 0, len(cfg.Pair.IPsAutorisees))
	for _, p := range cfg.Pair.IPsAutorisees {
		autorisees = append(autorisees, net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())})
	}
	err = wg.ConfigureDevice(cfg.Nom, wgtypes.Config{
		PrivateKey:   &privee,
		ReplacePeers: true,
		Peers: []wgtypes.PeerConfig{{
			PublicKey: publique, Endpoint: pointAcces, ReplaceAllowedIPs: true, AllowedIPs: autorisees,
			PersistentKeepaliveInterval: &keepalive,
		}},
	})
	if err != nil {
		return fmt.Errorf("configuration WireGuard : %w", err)
	}
	return conn.Link.Set(&rtnetlink.LinkMessage{
		Family: unix.AF_UNSPEC, Index: index, Flags: unix.IFF_UP, Change: unix.IFF_UP,
	})
}

// interfaceWG returns the interface's index, created if it does not
// exist, and sets its MTU.
func (l *LienNoyau) interfaceWG(conn *rtnetlink.Conn, cfg ConfigInterface) (uint32, error) {
	iface, err := net.InterfaceByName(cfg.Nom)
	if err != nil {
		err = conn.Link.New(&rtnetlink.LinkMessage{
			Family: unix.AF_UNSPEC,
			Attributes: &rtnetlink.LinkAttributes{
				Name: cfg.Nom, MTU: uint32(cfg.MTU), Info: &rtnetlink.LinkInfo{Kind: "wireguard"},
			},
		})
		if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENODEV) {
			return 0, fmt.Errorf("%w (modprobe wireguard)", ErrNoyau)
		}
		if err != nil {
			return 0, fmt.Errorf("création de %s : %w", cfg.Nom, err)
		}
		if iface, err = net.InterfaceByName(cfg.Nom); err != nil {
			return 0, err
		}
	}
	index := uint32(iface.Index)
	if iface.MTU != cfg.MTU {
		err := conn.Link.Set(&rtnetlink.LinkMessage{
			Family: unix.AF_UNSPEC, Index: index, Attributes: &rtnetlink.LinkAttributes{MTU: uint32(cfg.MTU)},
		})
		if err != nil {
			return 0, fmt.Errorf("MTU de %s : %w", cfg.Nom, err)
		}
	}
	return index, nil
}

// adresse leaves only the wanted address on the interface.
func (l *LienNoyau) adresse(conn *rtnetlink.Conn, index uint32, voulue netip.Prefix) error {
	adresses, err := conn.Address.List()
	if err != nil {
		return err
	}
	presente := false
	for _, a := range adresses {
		if a.Index != index || a.Attributes == nil {
			continue
		}
		ip, ok := netip.AddrFromSlice(a.Attributes.Address)
		if ok && ip.Unmap() == voulue.Addr() && int(a.PrefixLength) == voulue.Bits() {
			presente = true
			continue
		}
		// Old address (renumbering): removed from the interface.
		if err := conn.Address.Delete(&a); err != nil {
			return fmt.Errorf("retrait de %v : %w", a.Attributes.Address, err)
		}
	}
	if presente {
		return nil
	}
	ip := net.IP(voulue.Addr().AsSlice())
	return conn.Address.New(&rtnetlink.AddressMessage{
		Family: unix.AF_INET, PrefixLength: uint8(voulue.Bits()), Scope: unix.RT_SCOPE_UNIVERSE, Index: index,
		Attributes: &rtnetlink.AddressAttributes{Address: ip, Local: ip},
	})
}

// Etat reads the peer's last handshake.
func (l *LienNoyau) Etat() (agentproto.EtatTunnel, error) {
	wg, err := wgctrl.New()
	if err != nil {
		return agentproto.EtatTunnel{Cause: CauseNoyau}, err
	}
	defer wg.Close()
	l.mu.Lock()
	nom := l.nom
	l.mu.Unlock()
	d, err := wg.Device(nom)
	if errors.Is(err, os.ErrNotExist) {
		return agentproto.EtatTunnel{Cause: CauseNoyau}, nil
	}
	if err != nil {
		return agentproto.EtatTunnel{}, err
	}
	var dernier time.Time
	for _, p := range d.Peers {
		if p.LastHandshakeTime.After(dernier) {
			dernier = p.LastHandshakeTime
		}
	}
	et := agentproto.EtatTunnel{}
	if !dernier.IsZero() {
		et.Handshake = dernier.Unix()
		et.Actif = time.Since(dernier) <= delaiHandshake
	}
	return et, nil
}
