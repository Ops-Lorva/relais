package reglages

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// changerWifiGestion serves POST /settings/wifi/management (admin,
// elevation): wifi_gestion "1" enables, "0" switches off the management
// Wi‑Fi of the whole fleet, except boxes that have their own setting.
func changerWifiGestion(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	v := r.PostFormValue(cleWifiGest)
	action := map[string]string{"1": "settings.audit.wifi_enabled", "0": "settings.audit.wifi_disabled"}[v]
	if action == "" {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.wifi_management"))
		return
	}
	if _, err := enregistrer(ctx, d, app.UtilisateurDe(ctx), map[string]string{cleWifiGest: v}, action); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/devices", http.StatusSeeOther)
}

// changerWifiBoitier serves POST /devices/{id}/wifi (admin, elevation):
// wifi_gestion "1" or "0" imposes its management Wi‑Fi on the box, empty
// returns it to the global setting. The settings move to the next
// version, broadcast to all: the application tracking stays per version.
func changerWifiBoitier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "settings.error.device"))
		return
	}
	if d.Agents.Lite(id) {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "settings.error.lite"))
		return
	}
	var surcharge any
	action := "settings.audit.device_wifi_global"
	switch r.PostFormValue(cleWifiGest) {
	case "":
	case "1":
		surcharge, action = 1, "settings.audit.device_wifi_enabled"
	case "0":
		surcharge, action = 0, "settings.audit.device_wifi_disabled"
	default:
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.wifi_management"))
		return
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE boitiers SET wifi_gestion = ? WHERE id = ? AND revoque_le IS NULL`, surcharge, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "settings.error.device"))
		return
	}
	v, err := monterVersion(ctx, tx)
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		err = publier(ctx, d, app.UtilisateurDe(ctx), &id, action, v)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/devices/"+strconv.FormatInt(id, 10)+"/network", http.StatusSeeOther)
}

// WifiGestion is a box's management Wi‑Fi, for its sheet.
type WifiGestion struct {
	Surcharge   string // "": follows the global setting; "1" enabled; "0" off
	GlobalActif bool   // global setting
	Coupe       bool   // reported by the box: off
	SSID        string // reported by the box: active SSID, "" otherwise
}

// Actif says whether the management Wi‑Fi must be enabled on the box.
func (g WifiGestion) Actif() bool {
	if g.Surcharge == "" {
		return g.GlobalActif
	}
	return g.Surcharge == "1"
}

// WifiBoitier returns the box's wanted and reported management Wi‑Fi.
func WifiBoitier(ctx context.Context, d *app.Deps, boitierID int64) (WifiGestion, error) {
	var g WifiGestion
	e, err := lire(ctx, d)
	if err != nil {
		return g, err
	}
	g.GlobalActif = e.WifiGestion
	var s sql.NullInt64
	err = d.DB.QueryRowContext(ctx, `SELECT wifi_gestion, wifi_desactive, IFNULL(wifi_ssid, '') FROM boitiers WHERE id = ?`, boitierID).
		Scan(&s, &g.Coupe, &g.SSID)
	if errors.Is(err, sql.ErrNoRows) {
		return g, nil
	}
	if s.Valid {
		g.Surcharge = strconv.FormatInt(s.Int64, 10)
	}
	return g, err
}
