package configs

import (
	"context"
	"errors"
	"slices"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// ErrInterdit : ni admin ni technicien du site de la configuration.
var ErrInterdit = errors.New("configs: configuration en clair réservée à l'admin et aux techniciens du site")

// ClairDepot applique au dépôt running ou startup d'une exécution,
// téléchargé déchiffré depuis son suivi (executions), le droit et le
// journal d'une configuration en clair : admin, ou technicien du site de
// l'exécution (exécution sans site : admin seulement), sinon ErrInterdit ;
// puis configs.audit.secrets_downloaded (« <exécution> <nom> (<type>) »).
// L'élévation reste à l'appelant.
func ClairDepot(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, siteID *int64, execID, nom, typ string) error {
	if !duSite(u, siteID) {
		return ErrInterdit
	}
	return journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &boitierID, "configs.audit.secrets_downloaded", execID+" "+nom+" ("+typ+")")
}

// duSite : admin, ou technicien ayant droit au site (non nul) ; tout autre
// rôle, jamais.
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
