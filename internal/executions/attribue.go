package executions

import (
	"context"
	"errors"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// ErrRefuse: the user is neither admin nor technician of the box's site.
var ErrRefuse = errors.New("executions: utilisateur sans droit d'agir sur ce boîtier")

// peutLancerPour says whether u can launch, on a box of site siteID, a
// script that acts on the device: admin, or technician of the site (all
// sites, or this site by name; a box without a site: admin only). Any
// other role is refused: auth.PeutAgir. The scripts.lancer right is also
// needed.
func peutLancerPour(u *app.Utilisateur, siteID *int64) bool {
	return auth.PeutAgir(u, siteID) && u.Peut(droits.ScriptsLancer)
}

// LancerPour launches, at u's request, role script scriptID on the box
// (reread or deletion on the device requested from a hub page): same
// checks as LancerSysteme, same vault credential as the automatic reread
// (IdentifiantPour: to a declared connection only, none otherwise), but
// the execution is attributed to u (lance_par, log, credential_used,
// execution.lancer), without a system trigger. u must be admin or
// technician of the box's site (ErrRefuse); the script must carry a role
// (ErrDemande). Elevation stays the HTTP handler's job.
func LancerPour(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID, scriptID int64, params map[string]string, connexion string) (string, error) {
	if u == nil {
		return "", ErrRefuse
	}
	return lancerHub(ctx, d, u, boitierID, scriptID, params, 0, connexion, "")
}
