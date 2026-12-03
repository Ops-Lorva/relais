package outils

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// HandlerCaptures sert POST /agent/v1/captures?outil=<id> : le boîtier,
// authentifié par son jeton, dépose la capture d'un outil (corps pcapng,
// agentproto.TailleMaxCapture au plus, empreinte dans
// agentproto.EnteteSHA256). Bouchon jusqu'à la tâche 5 du jalon 4 : 501.
func HandlerCaptures(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "dépôt des captures non servi", http.StatusNotImplemented)
	})
}
