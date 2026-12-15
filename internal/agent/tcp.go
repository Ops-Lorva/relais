package agent

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// delaiTCP bounds the opening of a tcp stream.
const delaiTCP = 5 * time.Second

// ouvrirTCP connects a tcp stream to the box's sshd (CibleSSH, compared
// as is) or to a literal address (agentproto.CibleValide: private or
// public, canonical form, no name resolved; never loopback, link-local,
// multicast nor broadcast), outside the box's addresses and its tunnels'
// networks: the hub reaches what the box's routing reaches, never the
// box's own services. The hub judges what is declared.
// In lite, the host's own LAN addresses are reached too, any port: they
// are those of the service it carries (a controller's web UI).
func (f *Fournisseur) ouvrirTCP(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	adresse := f.cibleTCP
	if f.cfg.Lite && o.Cible == agentproto.CibleSSH {
		// The jump would land on the shared host's own sshd.
		return nil, agentproto.ErrLiteRefused
	}
	if o.Cible != agentproto.CibleSSH {
		if !agentproto.CibleValide(o.Cible) {
			return nil, ErrCibleRefusee
		}
		a := netip.MustParseAddrPort(o.Cible).Addr()
		if f.cibleDuBoitier(a) && !(f.cfg.Lite && f.adresseHoteLAN(a)) {
			return nil, ErrCibleRefusee
		}
		adresse = o.Cible
	}
	ctx, fin := context.WithTimeout(ctx, delaiTCP)
	defer fin()
	c, err := f.composerTCP(ctx, adresse)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil, ErrConnexionRefusee
	}
	if err != nil {
		return nil, err
	}
	return fluxTCP{c}, nil
}

// cibleDuBoitier says whether a is an address of the box or falls within
// the network of the tunnel to the hub or of another tunnel of the box.
func (f *Fournisseur) cibleDuBoitier(a netip.Addr) bool {
	agentclient.VerrouEtat.Lock()
	var reseau string
	if f.etat.Tunnel != nil {
		reseau = f.etat.Tunnel.Reseau
	}
	agentclient.VerrouEtat.Unlock()
	if p, err := netip.ParsePrefix(reseau); err == nil && p.Contains(a) {
		return true
	}
	for _, p := range f.reseauxBoitier() {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// adresseHoteLAN says whether a is one of the host's LAN addresses
// (adressesLAN), outside the network of the tunnel to the hub and of the
// host's tunnels. Never loopback.
func (f *Fournisseur) adresseHoteLAN(a netip.Addr) bool {
	if a.IsLoopback() || !slices.Contains(f.adressesLAN(), a) {
		return false
	}
	agentclient.VerrouEtat.Lock()
	var reseau string
	if f.etat.Tunnel != nil {
		reseau = f.etat.Tunnel.Reseau
	}
	agentclient.VerrouEtat.Unlock()
	if p, err := netip.ParsePrefix(reseau); err == nil && p.Contains(a) {
		return false
	}
	for _, p := range f.reseauxBoitier() {
		// The whole networks are those of the tunnel interfaces.
		if p.Bits() < p.Addr().BitLen() && p.Contains(a) {
			return false
		}
	}
	return true
}

// adressesLAN returns the host's addresses on its LAN interfaces: neither
// loopback, nor a tunnel (InterfaceTunnel), nor a container or virtual
// machine interface (VirtualInterface).
func adressesLAN() []netip.Addr {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var r []netip.Addr
	for _, i := range interfaces {
		if i.Flags&net.FlagLoopback != 0 || InterfaceTunnel(i.Name) || VirtualInterface(i.Name) {
			continue
		}
		adresses, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, ad := range adresses {
			if n, ok := ad.(*net.IPNet); ok {
				if a, ok := netip.AddrFromSlice(n.IP); ok && !a.Unmap().IsLoopback() {
					r = append(r, a.Unmap())
				}
			}
		}
	}
	return r
}

// composerTCP opens a tcp connection to adresse.
func composerTCP(ctx context.Context, adresse string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", adresse)
}

// reseauxBoitier returns the box's addresses, each on its own (/32,
// /128), and the whole networks of its tunnel interfaces
// (InterfaceTunnel).
func reseauxBoitier() []netip.Prefix {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var r []netip.Prefix
	for _, i := range interfaces {
		adresses, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, ad := range adresses {
			n, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			a, ok := netip.AddrFromSlice(n.IP)
			if !ok {
				continue
			}
			a = a.Unmap()
			r = append(r, netip.PrefixFrom(a, a.BitLen()))
			if InterfaceTunnel(i.Name) {
				bits, _ := n.Mask.Size()
				r = append(r, netip.PrefixFrom(a, bits).Masked())
			}
		}
	}
	return r
}

// fluxTCP carries the bytes of a tcp connection, without any other
// encoding. No half-close: the end of reading closes the whole stream
// (EOF, "fin du flux").
type fluxTCP struct{ net.Conn }

func (fluxTCP) Taille(cols, lignes int) error { return nil }
func (fluxTCP) Break() error                  { return nil }
