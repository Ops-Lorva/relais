package agent

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// delaiTCP borne l'ouverture d'un flux tcp.
const delaiTCP = 5 * time.Second

// ouvrirTCP relie un flux tcp au sshd du boîtier (CibleSSH, comparée telle
// quelle) ou à l'adresse d'un équipement (agentproto.CibleValide : forme
// canonique, aucun nom résolu), hors adresses du boîtier et réseaux de ses
// tunnels. Le hub seul juge de ce qui est déclaré : il peut déjà ouvrir un
// shell sur le boîtier, ce flux ne lui donne aucun droit de plus.
func (f *Fournisseur) ouvrirTCP(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	adresse := f.cibleTCP
	if o.Cible != agentproto.CibleSSH {
		if !agentproto.CibleValide(o.Cible) || f.cibleDuBoitier(netip.MustParseAddrPort(o.Cible).Addr()) {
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

// cibleDuBoitier dit si a est une adresse du boîtier ou tombe dans le
// réseau du tunnel vers le hub ou d'un autre tunnel du boîtier.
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

// composerTCP ouvre une connexion tcp vers adresse.
func composerTCP(ctx context.Context, adresse string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", adresse)
}

// reseauxBoitier rend les adresses du boîtier, chacune seule (/32, /128),
// et les réseaux entiers de ses interfaces de tunnel (InterfaceTunnel).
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

// fluxTCP porte les octets d'une connexion tcp, sans autre encodage. Pas de
// demi-fermeture : la fin de lecture ferme tout le flux (EOF, « fin du flux »).
type fluxTCP struct{ net.Conn }

func (fluxTCP) Taille(cols, lignes int) error { return nil }
func (fluxTCP) Break() error                  { return nil }
