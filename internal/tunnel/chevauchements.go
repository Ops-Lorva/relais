package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// Conflit is an already used network that overlaps the tunnel's.
type Conflit struct {
	Reseau netip.Prefix
	Source string // "hote" | "conteneur" | "boitier:<nom>"
}

// ErrAucunReseauLibre is returned by Proposer when all the candidate
// networks are taken.
var ErrAucunReseauLibre = errors.New("tunnel: aucun réseau libre de 10.77.0.0/24 à 10.99.0.0/24")

// interfacesConteneur returns the networks of the container's interfaces.
var interfacesConteneur = func() ([]netip.Prefix, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var r []netip.Prefix
	for _, i := range ifaces {
		adrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range adrs {
			if n, ok := a.(*net.IPNet); ok {
				ip, _ := netip.AddrFromSlice(n.IP)
				bits, _ := n.Mask.Size()
				if p := netip.PrefixFrom(ip.Unmap(), bits); p.IsValid() {
					r = append(r, p)
				}
			}
		}
	}
	return r, nil
}

// Chevauchements returns the known networks that overlap p: networks of
// the host (RELAIS_HOST_NETWORKS), interfaces of the container and
// addresses reported by the non-revoked boxes.
func Chevauchements(ctx context.Context, d *app.Deps, p netip.Prefix) ([]Conflit, error) {
	occupes, err := reseauxOccupes(ctx, d)
	if err != nil {
		return nil, err
	}
	var r []Conflit
	for _, c := range occupes {
		if c.Reseau.Overlaps(p) {
			r = append(r, c)
		}
	}
	return r, nil
}

// Proposer returns 10.77.0.0/24 if it is free, otherwise the first free
// one from 10.78.0.0/24 to 10.99.0.0/24.
func Proposer(ctx context.Context, d *app.Deps) (netip.Prefix, error) {
	occupes, err := reseauxOccupes(ctx, d)
	if err != nil {
		return netip.Prefix{}, err
	}
	for b := 77; b <= 99; b++ {
		p := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(b), 0, 0}), 24)
		libre := true
		for _, o := range occupes {
			if o.Reseau.Overlaps(p) {
				libre = false
				break
			}
		}
		if libre {
			return p, nil
		}
	}
	return netip.Prefix{}, ErrAucunReseauLibre
}

// reseauxOccupes returns all the known IPv4 networks, with their source.
func reseauxOccupes(ctx context.Context, d *app.Deps) ([]Conflit, error) {
	var r []Conflit
	for _, p := range d.Cfg.ReseauxHote {
		r = append(r, Conflit{Reseau: p.Masked(), Source: "hote"})
	}
	ifaces, err := interfacesConteneur()
	if err != nil {
		return nil, err
	}
	for _, p := range ifaces {
		if p.Addr().Is4() && !p.Addr().IsLoopback() {
			r = append(r, Conflit{Reseau: p.Masked(), Source: "conteneur"})
		}
	}
	lignes, err := d.DB.QueryContext(ctx, `
		SELECT nom, reseau_json FROM boitiers
		WHERE revoque_le IS NULL AND reseau_json IS NOT NULL ORDER BY nom`)
	if err != nil {
		return nil, err
	}
	defer lignes.Close()
	for lignes.Next() {
		var nom, texte string
		if err := lignes.Scan(&nom, &texte); err != nil {
			return nil, err
		}
		var res agentproto.Reseau
		if json.Unmarshal([]byte(texte), &res) != nil {
			continue
		}
		for _, a := range res.Adresses {
			if p, err := netip.ParsePrefix(a); err == nil && p.Addr().Is4() {
				r = append(r, Conflit{Reseau: p.Masked(), Source: "boitier:" + nom})
			}
		}
	}
	return r, lignes.Err()
}
