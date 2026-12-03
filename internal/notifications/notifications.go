// Package notifications envoie par mail et par webhook les événements du
// hub et les invitations. Tant que les envois ne sont pas en place, rien
// ne part.
package notifications

import (
	"context"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Demarrer abonne les notifications au bus d'événements et lance l'ouvrier
// des envois, jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {}

// Register monte les pages des notifications.
func Register(mux *http.ServeMux, d *app.Deps) {}

// EnvoyerInvitation envoie le lien d'invitation à l'utilisateur ; envoyee
// est faux si aucun mail n'est configuré (le lien est alors à transmettre
// à la main).
func EnvoyerInvitation(ctx context.Context, d *app.Deps, utilisateurID int64, lien string) (envoyee bool, err error) {
	return false, nil
}

// SMTPConfigure dit si un serveur de mail est configuré.
func SMTPConfigure(ctx context.Context, d *app.Deps) bool {
	return false
}
