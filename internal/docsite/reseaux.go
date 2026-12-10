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

// Reseau est un réseau documenté d'un site. VLAN nul : non renseigné.
type Reseau struct {
	ID, SiteID                                 int64
	Nom                                        string
	VLAN                                       int
	SousReseau, Passerelle, DHCPDebut, DHCPFin string
	Note                                       string
}

// Adresses rend le nombre d'adresses utilisables du sous-réseau IPv4
// (sans réseau ni diffusion au-delà d'un /31), 0 s'il n'est pas renseigné
// ou en IPv6.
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

// DHCP rend la plage DHCP à afficher, vide si elle n'est pas renseignée.
func (r Reseau) DHCP() string {
	if r.DHCPDebut == "" {
		return ""
	}
	return r.DHCPDebut + " – " + r.DHCPFin
}

// nettoyer contrôle et normalise la saisie.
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

const selectionReseaux = `SELECT id, site_id, nom, IFNULL(vlan, 0), sous_reseau, passerelle, dhcp_debut, dhcp_fin, note
	FROM site_reseaux WHERE retire_le IS NULL AND site_id = ?`

func scannerReseau(rows interface{ Scan(...any) error }) (Reseau, error) {
	var r Reseau
	err := rows.Scan(&r.ID, &r.SiteID, &r.Nom, &r.VLAN, &r.SousReseau, &r.Passerelle, &r.DHCPDebut, &r.DHCPFin, &r.Note)
	return r, err
}

// Reseaux rend les réseaux du site, par VLAN puis par nom.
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
		l = append(l, r)
	}
	return l, rows.Err()
}

// LireReseau rend le réseau id du site ; ErrIntrouvable s'il est retiré
// ou d'un autre site. Le site doit avoir été contrôlé par l'appelant.
func LireReseau(ctx context.Context, d *app.Deps, siteID, id int64) (Reseau, error) {
	return lireReseau(ctx, d, siteID, id)
}

func lireReseau(ctx context.Context, d *app.Deps, siteID, id int64) (Reseau, error) {
	r, err := scannerReseau(d.DB.QueryRowContext(ctx, selectionReseaux+` AND id = ?`, siteID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrIntrouvable
	}
	return r, err
}

// ecrireReseau crée (ID nul) ou modifie le réseau r du site ; rend son id.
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

// retirerReseau retire le réseau (retire_le) ; les Wi-Fi qui s'y
// rattachaient restent, sans réseau.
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

// noter écrit l'action au journal : le nom de l'objet et celui du site.
func noter(ctx context.Context, d *app.Deps, u *app.Utilisateur, action, nom string, s site) {
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, nom+" · "+s.Nom); err != nil {
		log.Printf("docsite: journal : %v", err)
	}
}

// entier lit un entier de formulaire ; vide vaut 0, autre chose -1.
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
