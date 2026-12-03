// Package sources lit les dépôts de scripts et de configurations déclarés
// sur le hub et les présente en lecture seule.
package sources

import (
	"context"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Demarrer lance la synchronisation périodique des sources, jusqu'à la fin
// de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {}

// Register monte les pages des sources.
func Register(mux *http.ServeMux, d *app.Deps) {}
