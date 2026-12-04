// Package publication tient les clés de publication du hub, la signature
// des scripts (phrase de passe ou signature hors ligne), leur publication
// vers tout le parc ou une sélection, la distribution de la liste aux
// boîtiers (message scripts) et le téléchargement des archives signées.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 6. D'ici là,
// rien n'est signé, publié ni téléchargeable.
package publication

import (
	"context"
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// ErrNonSigne : le script n'a pas de signature valide (ou bouchon).
var ErrNonSigne = errors.New("publication: script non signé")

// Register monte /settings/signing et les actions de signature et de
// publication sur la fiche d'un script ; envoie cle_publication à chaque
// connexion et écoute scripts.ok et confiance.etat.
func Register(mux *http.ServeMux, d *app.Deps) {}

// ScriptSigne rend la description signée de la version scriptID, à mettre
// dans agentproto.ExecutionLancer.Script ; ErrNonSigne sans signature.
// Utilisée par internal/executions.
func ScriptSigne(ctx context.Context, d *app.Deps, scriptID int64) (agentproto.ScriptPublie, error) {
	return agentproto.ScriptPublie{}, ErrNonSigne
}

// HandlerTelechargement sert GET /agent/v1/scripts/{slug}/{version} : le
// boîtier, authentifié par son jeton, télécharge l'archive d'un script
// signé. 404 pour un script non signé ou inconnu.
func HandlerTelechargement(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := tunnel.BoitierDuJeton(w, r, d); !ok {
			return
		}
		http.NotFound(w, r)
	})
}
