package executions

import (
	"context"
	"errors"
	"slices"

	"github.com/Ops-Lorva/relais/internal/app"
)

// ErrRefuse : l'utilisateur n'est ni admin ni technicien du site du
// boîtier.
var ErrRefuse = errors.New("executions: utilisateur sans droit d'agir sur ce boîtier")

// peutLancerPour dit si u peut lancer, sur un boîtier du site siteID, un
// script qui agit sur l'équipement : admin, ou technicien du site (tous
// sites, ou ce site nommément ; un boîtier sans site : admin seulement).
// Tout autre rôle est refusé.
func peutLancerPour(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil:
		return false
	case u.EstAdmin():
		return true
	case u.Role != "technicien":
		return false
	case u.TousSites:
		return true
	default:
		return siteID != nil && slices.Contains(u.Sites, *siteID)
	}
}

// LancerPour lance, à la demande de u, le script de rôle scriptID sur le
// boîtier (relecture ou suppression sur l'équipement demandées depuis une
// page du hub) : mêmes contrôles que LancerSysteme, même identifiant du
// coffre que la relecture automatique (IdentifiantPour : vers une
// connexion déclarée seulement, aucun sinon), mais l'exécution est
// attribuée à u (lance_par, journal, credential_used,
// execution.lancer), sans déclencheur système. u doit être admin ou
// technicien du site du boîtier (ErrRefuse) ; le script doit porter un
// rôle (ErrDemande). L'élévation reste à la charge du gestionnaire HTTP.
func LancerPour(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID, scriptID int64, params map[string]string, connexion string) (string, error) {
	if u == nil {
		return "", ErrRefuse
	}
	return lancerHub(ctx, d, u, boitierID, scriptID, params, 0, connexion, "")
}
