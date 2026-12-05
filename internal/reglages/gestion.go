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

// changerWifiGestion sert POST /settings/wifi/management (admin,
// élévation) : wifi_gestion « 1 » active, « 0 » coupe le Wi‑Fi de gestion
// de tout le parc, hors boîtiers qui ont leur propre réglage.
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

// changerWifiBoitier sert POST /devices/{id}/wifi (admin, élévation) :
// wifi_gestion « 1 » ou « 0 » impose au boîtier son Wi‑Fi de gestion,
// vide le rend au réglage global. Les réglages passent à la version
// suivante, diffusée à tous : le suivi d'application reste par version.
func changerWifiBoitier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "settings.error.device"))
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
	http.Redirect(w, r, "/devices/"+strconv.FormatInt(id, 10)+"?tab=network", http.StatusSeeOther)
}

// WifiGestion est le Wi‑Fi de gestion d'un boîtier, pour sa fiche.
type WifiGestion struct {
	Surcharge   string // "" : suit le réglage global ; "1" activé ; "0" coupé
	GlobalActif bool   // réglage global
	Coupe       bool   // remonté par le boîtier : coupé
	SSID        string // remonté par le boîtier : SSID actif, "" sinon
}

// Actif dit si le Wi‑Fi de gestion doit être activé sur le boîtier.
func (g WifiGestion) Actif() bool {
	if g.Surcharge == "" {
		return g.GlobalActif
	}
	return g.Surcharge == "1"
}

// WifiBoitier rend le Wi‑Fi de gestion voulu et remonté du boîtier.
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
