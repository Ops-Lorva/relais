// Package profils tient, côté hub, les profils réseau des boîtiers et les
// modèles par site (table profils_reseau), les pousse par le lien agent
// (profils, profil.activer) et reçoit profils.ok, profil.etat et
// profil.local.
package profils

import (
	"context"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Demarrer abonne le paquet aux connexions et messages des boîtiers et
// pousse les listes de profils, jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := nouveauService(d)
	s.brancher()
	tic := time.NewTicker(intervalle)
	go func() {
		defer tic.Stop()
		s.boucle(ctx, tic.C)
	}()
}
