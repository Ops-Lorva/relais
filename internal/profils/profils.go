// Package profils holds, on the hub side, the boxes' network profiles and
// the per-site templates (profils_reseau table), pushes them through the
// agent link (profils, profil.activer) and receives profils.ok,
// profil.etat and profil.local.
package profils

import (
	"context"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Demarrer subscribes the package to the boxes' connections and messages
// and pushes the profile lists, until the end of ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := nouveauService(d)
	s.brancher()
	tic := time.NewTicker(intervalle)
	go func() {
		defer tic.Stop()
		s.boucle(ctx, tic.C)
	}()
}
