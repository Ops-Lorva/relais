package sessions

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// HandlerDepot reçoit une session de console ouverte sur le boîtier
// (POST /agent/v1/sessions, jeton d'agent, multipart "meta" + "cast") : le
// hub la chiffre et l'ajoute aux sessions du boîtier, origine « boitier ».
// Tâche 9 ; 501 en attendant.
func HandlerDepot(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "dépôt des sessions locales pas encore servi", http.StatusNotImplemented)
	})
}
