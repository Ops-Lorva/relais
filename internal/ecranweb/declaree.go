package ecranweb

import (
	"context"
	"net/url"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
)

// declaree says whether the host of cible (agentproto.CibleWeb form) is a
// declared address of box id. A read error counts as no.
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
