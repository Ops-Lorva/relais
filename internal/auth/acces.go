package auth

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Droit restricts a handler to accounts that have the right (code from
// internal/droits) or, if several are given, one of them: 403 for the
// others.
func Droit(h http.HandlerFunc, droits ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !app.UtilisateurDe(r.Context()).PeutUn(droits...) {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
			return
		}
		h(w, r)
	}
}

// Admin restricts a handler to the Administrateur group: 403 for the
// others.
func Admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !app.UtilisateurDe(r.Context()).EstAdmin() {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
			return
		}
		h(w, r)
	}
}

// PeutVoirSite says whether the user sees the boxes of the site; a nil
// siteID designates a box without a site (revoked, or from before the
// default site): admin only, like PeutAgir. The console, the shell, the
// jump host and the SSH keys of such a box follow this rule (I2 of the v1
// audit). The default site is in u.Sites of every limited account
// (sites_visibles view). A client account sees no box (CanReadSiteDoc
// for its documentation).
func PeutVoirSite(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil, u.IsClient():
		return false
	case u.EstAdmin():
		return true
	case siteID == nil:
		return false
	case u.TousSites:
		return true
	default:
		return slices.Contains(u.Sites, *siteID)
	}
}

// PeutAgir says whether u can act on the device plugged into a box of
// site siteID (prepare an operation, read back…): admin, or technician of
// all sites or of this site (every technician is one of the default
// site); nil siteID (box without a site, file filed outside any site):
// admin only.
func PeutAgir(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil, u.IsClient():
		return false
	case u.EstAdmin():
		return true
	case u.Role != "technicien" || siteID == nil:
		return false
	case u.TousSites:
		return true
	default:
		return slices.Contains(u.Sites, *siteID)
	}
}

// FiltreBoitiers returns the SQL fragment (and its arguments) that
// restricts a query on boitiers, aliased alias, to the boxes visible to u.
// It is also used for the library folders, where a NULL site_id is the
// shared library: a row without a site stays visible to everyone; access
// to a box without a site goes through PeutVoirSite (admin only). A
// client account sees nothing, not even the shared library.
func FiltreBoitiers(u *app.Utilisateur, alias string) (string, []any) {
	col := "site_id"
	if alias != "" {
		col = alias + ".site_id"
	}
	switch {
	case u == nil, u.IsClient():
		return "1=0", nil
	case u.EstAdmin() || u.TousSites:
		return "1=1", nil
	case len(u.Sites) == 0:
		return col + " IS NULL", nil
	}
	args := make([]any, len(u.Sites))
	for i, s := range u.Sites {
		args[i] = s
	}
	return "(" + col + " IS NULL OR " + col + " IN (?" + strings.Repeat(", ?", len(u.Sites)-1) + "))", args
}
