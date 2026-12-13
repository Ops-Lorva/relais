package docsite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Securites lists the security modes of a Wi-Fi, in form order ("": not
// filled in).
var Securites = []string{"", "ouvert", "wpa2", "wpa3", "entreprise"}

// Wifi is a documented Wi-Fi of a site. Zero ReseauID: not attached.
// Reseau: its name, read-only. AvecMotDePasse: a sealed password is
// stored; its value is only read by the reveal (revelerWifi). MotDePasse
// and EffacerMotDePasse are the input of the window, never read back:
// empty MotDePasse keeps the stored password.
type Wifi struct {
	ID, SiteID           int64
	SSID, Securite, Note string
	ReseauID             int64
	Reseau               string
	AvecMotDePasse       bool
	MotDePasse           string
	EffacerMotDePasse    bool
}

// colonneMotDePasse is the sealed column of the password; its key in the
// reveal response, as a credential's (credentials.field.mdp).
const colonneMotDePasse = "mdp"

const selectionWifi = `SELECT w.id, w.site_id, w.ssid, w.securite, w.note, IFNULL(r.id, 0), IFNULL(r.nom, ''), w.mdp IS NOT NULL
	FROM site_wifi w
	LEFT JOIN site_reseaux r ON r.id = w.reseau_id AND r.retire_le IS NULL
	WHERE w.retire_le IS NULL AND w.site_id = ?`

func scannerWifi(rows interface{ Scan(...any) error }) (Wifi, error) {
	var w Wifi
	err := rows.Scan(&w.ID, &w.SiteID, &w.SSID, &w.Securite, &w.Note, &w.ReseauID, &w.Reseau, &w.AvecMotDePasse)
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

// identifiantsDuSite returns the site credentials that a device can
// attach to: their names only.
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
// its id. The attached network must be the site's. A typed password is
// sealed; empty, the stored one stays unless EffacerMotDePasse; an open
// Wi-Fi has none.
func ecrireWifi(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, w Wifi) (int64, error) {
	w.SSID, w.Note = strings.TrimSpace(w.SSID), strings.TrimSpace(w.Note)
	if w.SSID == "" {
		return 0, ErrSaisie{"sitedoc.error.ssid"}
	}
	if !slices.Contains(Securites, w.Securite) {
		return 0, ErrSaisie{"sitedoc.error.security"}
	}
	var reseau any
	if w.ReseauID != 0 {
		if _, err := lireReseau(ctx, d, s.ID, w.ReseauID); err != nil {
			return 0, ErrSaisie{"sitedoc.error.network"}
		}
		reseau = w.ReseauID
	}
	// mdp: the sealed value to write; garder: keep the stored one.
	var mdp []byte
	garder := false
	switch {
	case w.Securite == "ouvert":
	case w.MotDePasse != "":
		var err error
		if mdp, err = d.Cles.Sceller([]byte(w.MotDePasse)); err != nil {
			return 0, err
		}
	case !w.EffacerMotDePasse:
		garder = true
	}
	maintenant := time.Now().Unix()
	if w.ID == 0 {
		res, err := d.DB.ExecContext(ctx, `INSERT INTO site_wifi (site_id, ssid, reseau_id, securite, mdp, note, cree_le, modifie_le)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, s.ID, w.SSID, reseau, w.Securite, mdp, w.Note, maintenant, maintenant)
		if err != nil {
			return 0, err
		}
		noter(ctx, d, u, "journal.site_wifi_created", w.SSID, s)
		return res.LastInsertId()
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE site_wifi SET ssid = ?, reseau_id = ?, securite = ?, mdp = CASE WHEN ? THEN mdp ELSE ? END, note = ?, modifie_le = ?
		WHERE id = ? AND site_id = ? AND retire_le IS NULL`, w.SSID, reseau, w.Securite, garder, mdp, w.Note, maintenant, w.ID, s.ID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrIntrouvable
	}
	noter(ctx, d, u, "journal.site_wifi_updated", w.SSID, s)
	return w.ID, nil
}

// motDePasseWifi returns the unsealed password of Wi-Fi id of the site,
// "" if none, without check or log (revelerWifi, the export).
func motDePasseWifi(ctx context.Context, d *app.Deps, siteID, id int64) (string, error) {
	var b []byte
	err := d.DB.QueryRowContext(ctx, `SELECT mdp FROM site_wifi WHERE id = ? AND site_id = ? AND retire_le IS NULL`, id, siteID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrIntrouvable
	}
	if err != nil || len(b) == 0 {
		return "", err
	}
	clair, err := d.Cles.Ouvrir(b)
	if err != nil {
		return "", fmt.Errorf("docsite: Wi-Fi %d, password unreadable", id) // never the value
	}
	return string(clair), nil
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
