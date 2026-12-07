package docsite

import (
	"context"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/outils"
)

// releve est le dernier relevé d'un réseau : le scan qu'un boîtier du
// site a mené sur son sous-réseau, lancé à la demande.
type releve struct {
	Existe             bool
	Hotes              []Hote
	Le                 int64
	BoitierID          int64
	Boitier, Execution string
}

// Chemin rend l'adresse du résultat du scan.
func (v releve) Chemin() string {
	return "/devices/" + strconv.FormatInt(v.BoitierID, 10) + "/tools/runs/" + v.Execution
}

// relevable dit si le sous-réseau de r se prête à un relevé : IPv4, d'un
// /22 au plus.
func relevable(r Reseau) bool {
	p, err := netip.ParsePrefix(r.SousReseau)
	return err == nil && p.Addr().Is4() && p.Bits() >= outils.PrefixeScanMin
}

// lireReleve rend le dernier relevé du réseau r, vide s'il n'y en a pas.
func lireReleve(ctx context.Context, d *app.Deps, r Reseau) (releve, error) {
	if !relevable(r) {
		return releve{}, nil
	}
	x, ok, err := outils.DernierReleve(ctx, d, r.SiteID, r.SousReseau)
	if err != nil || !ok {
		return releve{}, err
	}
	v := releve{Existe: true, Le: x.Le, BoitierID: x.BoitierID, Boitier: x.Boitier, Execution: x.Execution}
	for _, h := range x.Hotes {
		v.Hotes = append(v.Hotes, Hote{IP: h.IP, MAC: h.MAC, Fabricant: h.Fabricant, Nom: h.Nom})
	}
	return v, nil
}

// boitierChoix est un boîtier du site, en ligne, qui peut mener un relevé.
type boitierChoix struct {
	ID  int64
	Nom string
}

func boitiersEnLigne(ctx context.Context, d *app.Deps, siteID int64) ([]boitierChoix, error) {
	if d.Agents == nil {
		return nil, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []boitierChoix
	for rows.Next() {
		var b boitierChoix
		if err := rows.Scan(&b.ID, &b.Nom); err != nil {
			return nil, err
		}
		if d.Agents.EnLigne(b.ID) {
			l = append(l, b)
		}
	}
	return l, rows.Err()
}

// Fiche rend l'adresse du formulaire de création d'un équipement,
// prérempli de ce que le relevé a lu de l'adresse.
func (a Adresse) Fiche(s site) string {
	q := url.Values{"adresse": {a.Adresse}}
	for k, v := range map[string]string{"nom": a.Nom, "mac": a.MAC, "marque": a.Fabricant} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return s.CheminEquipements() + "/new?" + q.Encode()
}
