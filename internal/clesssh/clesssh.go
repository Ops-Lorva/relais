// Package clesssh calcule, côté hub, la liste des clés SSH admises sur
// chaque boîtier (utilisateurs actifs qui voient son site), la pousse
// (cles_ssh) et reçoit cles_ssh.ok et ssh.connexion (événement
// boitier.ssh).
package clesssh

import (
	"context"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Demarrer lance le recalcul et l'envoi des listes de clés, et reçoit les
// connexions SSH remontées, jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := nouveauService(d)
	s.brancher()
	tic := time.NewTicker(intervalle)
	go func() {
		defer tic.Stop()
		s.boucle(ctx, tic.C)
	}()
}
