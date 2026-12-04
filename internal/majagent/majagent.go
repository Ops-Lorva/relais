// Package majagent met à jour l'agent des boîtiers depuis le hub : versions
// disponibles (Releases agent-* ou .deb téléversé), signature, déploiement
// progressif (politique auto) ou boîtier par boîtier (manuel), suivi par
// maj.etat.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 10. D'ici là,
// aucune version n'est proposée ni téléchargeable.
package majagent

import (
	"context"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// Register monte /settings/agent (admin) et écoute maj.etat.
func Register(mux *http.ServeMux, d *app.Deps) {}

// Demarrer fait avancer les déploiements en cours (lots, arrêt au premier
// échec) jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {}

// HandlerTelechargement sert GET /agent/v1/updates/{id} : le boîtier,
// authentifié par son jeton, télécharge le paquet visé pour lui. 404 sinon.
func HandlerTelechargement(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := tunnel.BoitierDuJeton(w, r, d); !ok {
			return
		}
		http.NotFound(w, r)
	})
}
