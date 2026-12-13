package reglages

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// dureeElevation returns the recorded identity confirmation window, in
// minutes; the default for an unset or unreadable setting.
func dureeElevation(ctx context.Context, d *app.Deps) int {
	var e etat
	e.poser(cleElevation, defauts[cleElevation])
	if v, chiffre, err := store.LireReglage(ctx, d.DB, cleElevation); err == nil && !chiffre && len(v) > 0 {
		e.poser(cleElevation, string(v))
	}
	return e.ElevationDuree
}

// appliquerElevation hands the recorded window to auth, which holds it in
// memory for every request under elevation.
func appliquerElevation(ctx context.Context, d *app.Deps) {
	auth.FixerDureeElevation(time.Duration(dureeElevation(ctx, d)) * time.Minute)
}

// changerElevation serves POST /settings/elevation (settings right, strict
// elevation even when switched off): elevation_duree, one of
// DureesElevation. Hub only: outside the boxes' settings version.
func changerElevation(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	v := r.PostFormValue(cleElevation)
	n, err := strconv.Atoi(v)
	if err != nil || strconv.Itoa(n) != v || !slices.Contains(DureesElevation, n) {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.elevation"))
		return
	}
	if _, err := d.DB.ExecContext(ctx,
		`INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)
		 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = 0`, cleElevation, v); err != nil {
		erreurInterne(w, r, err)
		return
	}
	appliquerElevation(ctx, d)
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "settings.audit.elevation", v); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/devices", http.StatusSeeOther)
}

// choixElevation is an option of the identity confirmation menu.
type choixElevation struct {
	Valeur  int
	Libelle string
}

// choixElevations returns the menu's options, labelled in ctx's language.
func choixElevations(ctx context.Context) []choixElevation {
	l := make([]choixElevation, 0, len(DureesElevation))
	for _, n := range DureesElevation {
		c := choixElevation{Valeur: n}
		switch {
		case n == 0:
			c.Libelle = i18n.TC(ctx, "settings.hub.elevation.off")
		case n%60 == 0:
			c.Libelle = i18n.TC(ctx, "settings.hub.elevation.hours", n/60)
		default:
			c.Libelle = i18n.TC(ctx, "settings.hub.elevation.minutes", n)
		}
		l = append(l, c)
	}
	return l
}
