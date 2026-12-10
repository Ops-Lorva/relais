package docsite

import (
	"context"
	"net/netip"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/outils"
)

func init() { identifiants.WebTargets = webTargets }

// webTargets returns the site's devices attached to a credential, by
// name, for the credentials' browser export: each address the device
// holds (primary, interfaces, ports), with the open ports read by the
// last port scan of the address's network when there is one.
func webTargets(ctx context.Context, d *app.Deps, siteID int64) ([]identifiants.WebTarget, error) {
	equipements, err := Equipements(ctx, d, siteID)
	if err != nil {
		return nil, err
	}
	reseaux, err := Reseaux(ctx, d, siteID)
	if err != nil {
		return nil, err
	}
	// Open ports per network (nil: no port scan), read once.
	scans := map[int64]map[string][]int{}
	ports := func(r Reseau) (map[string][]int, error) {
		if m, ok := scans[r.ID]; ok {
			return m, nil
		}
		var m map[string][]int
		if relevable(r) {
			x, ok, err := outils.DerniersPorts(ctx, d, siteID, r.SousReseau)
			if err != nil {
				return nil, err
			}
			if ok {
				m = map[string][]int{}
				for _, h := range x.Hotes {
					m[h.IP] = h.Ports
				}
			}
		}
		scans[r.ID] = m
		return m, nil
	}
	var l []identifiants.WebTarget
	for _, e := range equipements {
		if e.IdentifiantID == 0 {
			continue
		}
		t := identifiants.WebTarget{Device: e.Nom, CredentialID: e.IdentifiantID}
		adresses := []string{e.Adresse}
		for _, i := range e.Lignes() {
			adresses = append(adresses, i.Adresse)
		}
		vues := map[string]bool{}
		for _, a := range adresses {
			ip, err := netip.ParseAddr(a)
			if err != nil || vues[ip.String()] {
				continue
			}
			vues[ip.String()] = true
			w := identifiants.WebAddress{IP: ip.String()}
			if r := ReseauDe(reseaux, w.IP); r.ID != 0 {
				m, err := ports(r)
				if err != nil {
					return nil, err
				}
				if m != nil {
					w.Scanned, w.Ports = true, m[w.IP]
				}
			}
			t.Addresses = append(t.Addresses, w)
		}
		l = append(l, t)
	}
	return l, nil
}
