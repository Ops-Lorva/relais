package ecranweb

import (
	"context"
	"net/url"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
)

// declaree dit si l'hôte de cible (forme d'agentproto.CibleWeb) est une
// adresse déclarée du boîtier id. Une erreur de lecture vaut non.
func declaree(ctx context.Context, d *app.Deps, id int64, cible string) bool {
	u, err := url.Parse(cible)
	if err != nil || u.Hostname() == "" {
		return false
	}
	l, err := connexions.Liste(ctx, d, id)
	if err != nil {
		return false
	}
	for _, c := range l {
		if c.Adresse == u.Hostname() {
			return true
		}
	}
	return false
}
