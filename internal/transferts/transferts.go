// Package transferts prépare les fichiers de la bibliothèque sur un
// boîtier et les lui sert par /agent/v1/files/{id}.
package transferts

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// ErrNonDisponible est rendue tant que les transferts ne sont pas en place.
var ErrNonDisponible = errors.New("transferts: non disponible")

// Handler sert GET /agent/v1/files/{id} aux boîtiers, authentifiés par
// leur jeton d'agent.
func Handler(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "non disponible", http.StatusNotImplemented)
	})
}

// Preparer demande au boîtier de télécharger le fichier et de le servir
// pendant duree ; rend l'identifiant du transfert.
func Preparer(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID, fichierID int64, duree time.Duration) (int64, error) {
	return 0, ErrNonDisponible
}
