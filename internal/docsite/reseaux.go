package docsite

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Reseau is a documented network of a site. Zero VLAN: not filled in.
type Reseau struct {
	ID, SiteID                                 int64
	Nom                                        string
	VLAN                                       int
	SousReseau, Passerelle, DHCPDebut, DHCPFin string
	Note                                       string
	// Survey: the network's automatic survey.
	Survey SurveySchedule
}

// Adresses returns the number of usable addresses of the IPv4 subnet
// (without network and broadcast beyond a /31), 0 if it is not filled in
// or IPv6.
func (r Reseau) Adresses() int {
	p, err := netip.ParsePrefix(r.SousReseau)
	if err != nil || !p.Addr().Is4() {
		return 0
	}
	n := 1 << (32 - p.Bits())
	if p.Bits() < 31 {
		n -= 2
	}
	return n
}

// DHCP returns the DHCP range to display, empty if it is not filled in.
func (r Reseau) DHCP() string {
	if r.DHCPDebut == "" {
		return ""
	}
	return r.DHCPDebut + " – " + r.DHCPFin
}

// nettoyer checks and normalizes the input.
func (r *Reseau) nettoyer() error {
	r.Nom, r.Note = strings.TrimSpace(r.Nom), strings.TrimSpace(r.Note)
	r.SousReseau, r.Passerelle = strings.TrimSpace(r.SousReseau), strings.TrimSpace(r.Passerelle)
	r.DHCPDebut, r.DHCPFin = strings.TrimSpace(r.DHCPDebut), strings.TrimSpace(r.DHCPFin)
	if r.Nom == "" {
		return ErrSaisie{"sitedoc.error.name"}
	}
	if r.VLAN < 0 || r.VLAN > 4094 {
		return ErrSaisie{"sitedoc.error.vlan"}
	}
	var p netip.Prefix
	if r.SousReseau != "" {
		var err error
		if p, err = netip.ParsePrefix(r.SousReseau); err != nil {
			return ErrSaisie{"sitedoc.error.subnet"}
		}
		p = p.Masked()
		r.SousReseau = p.String()
	}
	dans := func(s string) (netip.Addr, bool) {
		a, err := netip.ParseAddr(s)
		return a, err == nil && (!p.IsValid() || p.Contains(a))
	}
	if r.Passerelle != "" {
		a, ok := dans(r.Passerelle)
		if !ok {
			return ErrSaisie{"sitedoc.error.gateway"}
		}
		r.Passerelle = a.String()
	}
	if (r.DHCPDebut == "") != (r.DHCPFin == "") {
		return ErrSaisie{"sitedoc.error.dhcp"}
	}
	if r.DHCPDebut != "" {
		a, ok1 := dans(r.DHCPDebut)
		b, ok2 := dans(r.DHCPFin)
		if !ok1 || !ok2 || b.Less(a) {
			return ErrSaisie{"sitedoc.error.dhcp"}
		}
		r.DHCPDebut, r.DHCPFin = a.String(), b.String()
	}
	return nil
}

const selectionReseaux = `SELECT id, site_id, nom, IFNULL(vlan, 0), sous_reseau, passerelle, dhcp_debut, dhcp_fin, note,
	survey_time, IFNULL(survey_box_id, 0), IFNULL((SELECT b.nom FROM boitiers b WHERE b.id = survey_box_id), '')
	FROM site_reseaux WHERE retire_le IS NULL AND site_id = ?`

func scannerReseau(rows interface{ Scan(...any) error }) (Reseau, error) {
	var r Reseau
	err := rows.Scan(&r.ID, &r.SiteID, &r.Nom, &r.VLAN, &r.SousReseau, &r.Passerelle, &r.DHCPDebut, &r.DHCPFin, &r.Note, &r.Survey.Time, &r.Survey.BoxID, &r.Survey.BoxName)
	return r, err
}

// Reseaux returns the site's networks, by VLAN then by name.
func Reseaux(ctx context.Context, d *app.Deps, siteID int64) ([]Reseau, error) {
	rows, err := d.DB.QueryContext(ctx, selectionReseaux+` ORDER BY vlan IS NULL, vlan, nom COLLATE NOCASE, id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Reseau
	for rows.Next() {
		r, err := scannerReseau(rows)
		if err != nil {
			return nil, err
		}
		scrubNetwork(ctx, &r)
		l = append(l, r)
	}
	return l, rows.Err()
}

// LireReseau returns network id of the site; ErrIntrouvable if it is
// removed or from another site. The site must have been checked by the
// caller.
func LireReseau(ctx context.Context, d *app.Deps, siteID, id int64) (Reseau, error) {
	return lireReseau(ctx, d, siteID, id)
}

func lireReseau(ctx context.Context, d *app.Deps, siteID, id int64) (Reseau, error) {
	r, err := scannerReseau(d.DB.QueryRowContext(ctx, selectionReseaux+` AND id = ?`, siteID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrIntrouvable
	}
	scrubNetwork(ctx, &r)
	return r, err
}

// ecrireReseau creates (zero ID) or modifies network r of the site;
// returns its id.
func ecrireReseau(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, r Reseau) (int64, error) {
	if err := r.nettoyer(); err != nil {
		return 0, err
	}
	var vlan any
	if r.VLAN != 0 {
		vlan = r.VLAN
	}
	maintenant := time.Now().Unix()
	if r.ID == 0 {
		res, err := d.DB.ExecContext(ctx, `INSERT INTO site_reseaux (site_id, nom, vlan, sous_reseau, passerelle, dhcp_debut, dhcp_fin, note, cree_le, modifie_le)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, s.ID, r.Nom, vlan, r.SousReseau, r.Passerelle, r.DHCPDebut, r.DHCPFin, r.Note, maintenant, maintenant)
		if err != nil {
			return 0, err
		}
		noter(ctx, d, u, "journal.site_network_created", r.Nom, s)
		return res.LastInsertId()
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE site_reseaux SET nom = ?, vlan = ?, sous_reseau = ?, passerelle = ?, dhcp_debut = ?, dhcp_fin = ?, note = ?, modifie_le = ?
		WHERE id = ? AND site_id = ? AND retire_le IS NULL`, r.Nom, vlan, r.SousReseau, r.Passerelle, r.DHCPDebut, r.DHCPFin, r.Note, maintenant, r.ID, s.ID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrIntrouvable
	}
	noter(ctx, d, u, "journal.site_network_updated", r.Nom, s)
	return r.ID, nil
}

// retirerReseau removes the network (retire_le); the Wi-Fi networks that
// were attached to it remain, without a network.
func retirerReseau(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, id int64) error {
	r, err := lireReseau(ctx, d, s.ID, id)
	if err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE site_reseaux SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, maintenant, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_wifi SET reseau_id = NULL, modifie_le = ? WHERE reseau_id = ? AND retire_le IS NULL`, maintenant, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_network_retired", r.Nom, s)
	return nil
}

// noter writes the action to the journal: the name of the object, that
// of the site, then the extra parts.
func noter(ctx context.Context, d *app.Deps, u *app.Utilisateur, action, nom string, s site, extra ...string) {
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, strings.Join(append([]string{nom, s.Nom}, extra...), " · ")); err != nil {
		log.Printf("docsite: journal : %v", err)
	}
}

// entier reads an integer from a form; empty means 0, anything else -1.
func entier(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return -1
	}
	return n
}
