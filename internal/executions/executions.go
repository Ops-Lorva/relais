// Package executions lance les scripts depuis le hub (fiche d'un boîtier,
// fiche d'un script), suit leur avancement en direct, garde leur
// historique et leur sortie chiffrée, et reçoit les fichiers qu'ils
// déposent (relais_deposer), rangés selon la destination choisie.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 7. D'ici là,
// aucune page n'est montée et aucun dépôt n'est accepté.
package executions

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// Register monte /devices/{id}/scripts, /scripts/{id}/run, /executions et
// /executions/{id} ; écoute execution.*, liste et execution.locale.
func Register(mux *http.ServeMux, d *app.Deps) {}

// HandlerDepots sert POST /agent/v1/depots : le boîtier, authentifié par
// son jeton, dépose un fichier produit par une exécution (en-têtes
// agentproto.EnteteExecution, EnteteNom, EnteteDestination, EnteteSHA256 ;
// agentproto.TailleMaxDepot au plus). Bouchon : 501 une fois le jeton
// vérifié.
func HandlerDepots(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := tunnel.BoitierDuJeton(w, r, d); !ok {
			return
		}
		http.Error(w, "dépôt non disponible", http.StatusNotImplemented)
	})
}
