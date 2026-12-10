package clirequests

import (
	"context"
	"net/netip"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/docsite"
)

// Target is a device of a site that a box reaches on a declared
// connection: what Submit can aim at.
type Target struct {
	EquipmentID int64
	Name        string
	Address     string
	Connection  string // "ssh:<address>" or "telnet:<address>"
	BoxID       int64
	BoxName     string
	BoxOnline   bool
	// Platform and CredentialID: set on the connection by a person;
	// Unknown and 0 when not. NeedsHuman: no platform set, every command
	// waits for a human.
	Platform     cliguard.Platform
	CredentialID int64
	NeedsHuman   bool
}

// Targets lists the devices of site whose address is declared on one of
// its boxes, one entry per box and connection. Rights as Submit: site
// not seen, ErrNotFound; not allowed to run commands, ErrForbidden.
func Targets(ctx context.Context, d *app.Deps, u *app.Utilisateur, site int64) ([]Target, error) {
	if !auth.PeutVoirSite(u, &site) {
		return nil, ErrNotFound
	}
	if !mayRun(u, site) {
		return nil, ErrForbidden
	}
	type box struct {
		id       int64
		name     string
		declared []connexions.DeclaredConnection
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY id`, site)
	if err != nil {
		return nil, err
	}
	var boxes []box
	for rows.Next() {
		var b box
		if err := rows.Scan(&b.id, &b.name); err != nil {
			rows.Close()
			return nil, err
		}
		boxes = append(boxes, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range boxes {
		if boxes[i].declared, err = connexions.DeclaredAccess(ctx, d, boxes[i].id); err != nil {
			return nil, err
		}
	}
	equipment, err := docsite.Equipements(ctx, d, site)
	if err != nil {
		return nil, err
	}
	l := []Target{}
	for _, e := range equipment {
		a, err := netip.ParseAddr(strings.TrimSpace(e.Adresse))
		if err != nil || a.Zone() != "" {
			continue
		}
		for _, b := range boxes {
			for _, kind := range []string{"ssh", "telnet"} {
				c := kind + ":" + a.String()
				for _, x := range b.declared {
					if x.Value == c {
						p := connectionPlatform(x)
						l = append(l, Target{EquipmentID: e.ID, Name: e.Nom, Address: a.String(), Connection: c, BoxID: b.id, BoxName: b.name,
							BoxOnline: d.Agents.EnLigne(b.id), Platform: p, CredentialID: x.CredentialID, NeedsHuman: p == cliguard.Unknown})
					}
				}
			}
		}
	}
	return l, nil
}
