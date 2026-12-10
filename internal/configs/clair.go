package configs

import (
	"context"
	"errors"
	"slices"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// ErrInterdit: neither admin nor technician of the configuration's site.
var ErrInterdit = errors.New("configs: configuration en clair réservée à l'admin et aux techniciens du site")

// ClairDepot applies to the running or startup drop of an execution,
// downloaded decrypted from its tracking (executions), the right and the
// log of a configuration in clear: admin, or technician of the
// execution's site (execution without a site: admin only), otherwise
// ErrInterdit; then configs.audit.secrets_downloaded ("<execution> <name>
// (<type>)"). Elevation stays with the caller.
func ClairDepot(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, siteID *int64, execID, nom, typ string) error {
	if !duSite(u, siteID) {
		return ErrInterdit
	}
	return journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &boitierID, "configs.audit.secrets_downloaded", execID+" "+nom+" ("+typ+")")
}

// duSite: admin, or technician entitled to the (non-null) site; any other
// role, never.
func duSite(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil:
		return false
	case u.EstAdmin():
		return true
	case u.Role != "technicien" || siteID == nil:
		return false
	}
	return u.TousSites || slices.Contains(u.Sites, *siteID)
}
