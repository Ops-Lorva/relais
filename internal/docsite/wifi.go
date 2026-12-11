package docsite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Securites lists the security modes of a Wi-Fi, in form order ("": not
// filled in).
var Securites = []string{"", "ouvert", "wpa2", "wpa3", "entreprise"}

// Wifi is a documented Wi-Fi of a site. Zero ReseauID and IdentifiantID:
// not attached. Reseau and Identifiant: their names, read-only.
type Wifi struct {
	ID, SiteID              int64
	SSID, Securite, Note    string
	ReseauID, IdentifiantID int64
	Reseau, Identifiant     string
}

const selectionWifi = `SELECT w.id, w.site_id, w.ssid, w.securite, w.note, IFNULL(r.id, 0), IFNULL(r.nom, ''), IFNULL(i.id, 0), IFNULL(i.nom, '')
	FROM site_wifi w
	LEFT JOIN site_reseaux r ON r.id = w.reseau_id AND r.retire_le IS NULL
	LEFT JOIN identifiants i ON i.id = w.identifiant_id AND i.retire_le IS NULL AND i.archive_le IS NULL
	WHERE w.retire_le IS NULL AND w.site_id = ?`

func scannerWifi(rows interface{ Scan(...any) error }) (Wifi, error) {
	var w Wifi
	err := rows.Scan(&w.ID, &w.SiteID, &w.SSID, &w.Securite, &w.Note, &w.ReseauID, &w.Reseau, &w.IdentifiantID, &w.Identifiant)
	return w, err
}

// Wifis returns the site's Wi-Fi networks, by SSID.
func Wifis(ctx context.Context, d *app.Deps, siteID int64) ([]Wifi, error) {
	rows, err := d.DB.QueryContext(ctx, selectionWifi+` ORDER BY w.ssid COLLATE NOCASE, w.id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Wifi
	for rows.Next() {
		w, err := scannerWifi(rows)
		if err != nil {
			return nil, err
		}
		scrubWifi(ctx, &w)
		l = append(l, w)
	}
	return l, rows.Err()
}

func lireWifi(ctx context.Context, d *app.Deps, siteID, id int64) (Wifi, error) {
	w, err := scannerWifi(d.DB.QueryRowContext(ctx, selectionWifi+` AND w.id = ?`, siteID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrIntrouvable
	}
	scrubWifi(ctx, &w)
	return w, err
}

// Choix is an entry of a drop-down list.
type Choix struct {
	ID  int64
	Nom string
}

// identifiantsDuSite returns the site credentials that a Wi-Fi or a
// device can attach to: their names only.
func identifiantsDuSite(ctx context.Context, d *app.Deps, siteID int64) ([]Choix, error) {
	if forClient(ctx) {
		return nil, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM identifiants
		WHERE portee = 'site' AND site_id = ? AND retire_le IS NULL AND archive_le IS NULL ORDER BY nom COLLATE NOCASE, id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Choix
	for rows.Next() {
		var c Choix
		if err := rows.Scan(&c.ID, &c.Nom); err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, rows.Err()
}

// ecrireWifi creates (zero ID) or modifies Wi-Fi w of the site; returns
// its id. The attached network and credential must be the site's.
func ecrireWifi(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, w Wifi) (int64, error) {
	w.SSID, w.Note = strings.TrimSpace(w.SSID), strings.TrimSpace(w.Note)
	if w.SSID == "" {
		return 0, ErrSaisie{"sitedoc.error.ssid"}
	}
	if !slices.Contains(Securites, w.Securite) {
		return 0, ErrSaisie{"sitedoc.error.security"}
	}
	var reseau, identifiant any
	if w.ReseauID != 0 {
		if _, err := lireReseau(ctx, d, s.ID, w.ReseauID); err != nil {
			return 0, ErrSaisie{"sitedoc.error.network"}
		}
		reseau = w.ReseauID
	}
	if w.IdentifiantID != 0 {
		l, err := identifiantsDuSite(ctx, d, s.ID)
		if err != nil {
			return 0, err
		}
		if !slices.ContainsFunc(l, func(c Choix) bool { return c.ID == w.IdentifiantID }) {
			return 0, ErrSaisie{"sitedoc.error.credential"}
		}
		identifiant = w.IdentifiantID
	}
	maintenant := time.Now().Unix()
	if w.ID == 0 {
		res, err := d.DB.ExecContext(ctx, `INSERT INTO site_wifi (site_id, ssid, reseau_id, securite, identifiant_id, note, cree_le, modifie_le)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, s.ID, w.SSID, reseau, w.Securite, identifiant, w.Note, maintenant, maintenant)
		if err != nil {
			return 0, err
		}
		noter(ctx, d, u, "journal.site_wifi_created", w.SSID, s)
		return res.LastInsertId()
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE site_wifi SET ssid = ?, reseau_id = ?, securite = ?, identifiant_id = ?, note = ?, modifie_le = ?
		WHERE id = ? AND site_id = ? AND retire_le IS NULL`, w.SSID, reseau, w.Securite, identifiant, w.Note, maintenant, w.ID, s.ID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrIntrouvable
	}
	noter(ctx, d, u, "journal.site_wifi_updated", w.SSID, s)
	return w.ID, nil
}

func retirerWifi(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, id int64) error {
	w, err := lireWifi(ctx, d, s.ID, id)
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_wifi SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), id); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_wifi_retired", w.SSID, s)
	return nil
}
