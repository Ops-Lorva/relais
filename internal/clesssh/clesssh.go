// Package clesssh computes, on the hub side, the list of SSH keys allowed
// on each box (active users who see its site), pushes it (cles_ssh) and
// receives cles_ssh.ok and ssh.connexion (boitier.ssh event).
package clesssh

import (
	"context"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Demarrer starts the recomputation and sending of the key lists, and
// receives the reported SSH connections, until the end of ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := nouveauService(d)
	s.brancher()
	tic := time.NewTicker(intervalle)
	go func() {
		defer tic.Stop()
		s.boucle(ctx, tic.C)
	}()
}
