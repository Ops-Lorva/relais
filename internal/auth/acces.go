package auth

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Droit réserve un gestionnaire aux comptes qui ont le droit (code
// d'internal/droits) ou, s'il y en a plusieurs, l'un d'eux : 403 pour
// les autres.
func Droit(h http.HandlerFunc, droits ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !app.UtilisateurDe(r.Context()).PeutUn(droits...) {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
			return
		}
		h(w, r)
	}
}

// Admin réserve un gestionnaire au groupe Administrateur : 403 pour les
// autres.
func Admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !app.UtilisateurDe(r.Context()).EstAdmin() {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
			return
		}
		h(w, r)
	}
}

// PeutVoirSite dit si l'utilisateur voit les boîtiers du site ; siteID nil
// désigne un boîtier sans site (révoqué, ou d'avant le site par défaut) :
// admin seulement, comme PeutAgir. La console, le shell, le rebond et les
// clés SSH d'un tel boîtier suivent cette règle (I2 de l'audit v1). Le
// site par défaut est dans u.Sites de tout compte limité (vue
// sites_visibles).
func PeutVoirSite(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil:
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

// PeutAgir dit si u peut agir sur l'équipement branché à un boîtier du
// site siteID (préparer une opération, relire…) : admin, ou technicien de
// tous les sites ou de ce site (le site par défaut l'est de tout
// technicien) ; siteID nil (boîtier sans site, fichier rangé hors de tout
// site) : admin seulement.
func PeutAgir(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil:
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

// FiltreBoitiers rend le fragment SQL (et ses arguments) qui restreint une
// requête sur boitiers, d'alias alias, aux boîtiers visibles par u. Il
// sert aussi aux dossiers de la bibliothèque, où site_id NULL est la
// bibliothèque commune : une ligne sans site y reste visible de tous ;
// l'accès à un boîtier sans site passe par PeutVoirSite (admin seulement).
func FiltreBoitiers(u *app.Utilisateur, alias string) (string, []any) {
	col := "site_id"
	if alias != "" {
		col = alias + ".site_id"
	}
	switch {
	case u == nil:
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
