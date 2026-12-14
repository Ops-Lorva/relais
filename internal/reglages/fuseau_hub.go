package reglages

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// cleFuseauHub: hub only, the time zone of the dates written in the
// notifications; "" or absent: the process's zone (TZ).
const cleFuseauHub = "fuseau_hub"

// FuseauxHub is the fixed list of time zones offered for the hub: the
// boxes' list (Fuseaux, which the agent mirrors, left as is) completed
// with the main US and Canadian zones.
var FuseauxHub = []string{"Europe/Paris", "Europe/Brussels", "Europe/Zurich", "Europe/London",
	"America/St_Johns", "America/Halifax", "America/Montreal", "America/Toronto", "America/New_York",
	"America/Chicago", "America/Winnipeg", "America/Denver", "America/Edmonton", "America/Phoenix",
	"America/Los_Angeles", "America/Vancouver", "America/Anchorage", "Pacific/Honolulu", "UTC"}

// fuseauHub returns the recorded hub zone, "" if none or not offered.
func fuseauHub(ctx context.Context, d *app.Deps) string {
	if v, chiffre, err := store.LireReglage(ctx, d.DB, cleFuseauHub); err == nil && !chiffre && slices.Contains(FuseauxHub, string(v)) {
		return string(v)
	}
	return ""
}

// FuseauNotifications returns the time zone of the dates written in the
// notifications: the recorded hub zone, otherwise the process's.
func FuseauNotifications(ctx context.Context, d *app.Deps) *time.Location {
	if nom := fuseauHub(ctx, d); nom != "" {
		if loc, err := time.LoadLocation(nom); err == nil {
			return loc
		}
	}
	return time.Local
}

// fuseauServeur names the process's zone for the menu: its current
// abbreviation (time.Local is called "Local").
func fuseauServeur() string { return time.Now().In(time.Local).Format("MST") }

// changerFuseauHub serves POST /settings/hub/timezone (settings right):
// fuseau_hub, one of FuseauxHub or "" for the server's zone. Hub only:
// outside the boxes' settings version.
func changerFuseauHub(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	v := r.PostFormValue(cleFuseauHub)
	if v != "" && !slices.Contains(FuseauxHub, v) {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.timezone_list"))
		return
	}
	if _, err := time.LoadLocation(v); v != "" && err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.timezone_unknown"))
		return
	}
	if _, err := d.DB.ExecContext(ctx,
		`INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)
		 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = 0`, cleFuseauHub, v); err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "settings.audit.hub_timezone", v); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/devices", http.StatusSeeOther)
}
