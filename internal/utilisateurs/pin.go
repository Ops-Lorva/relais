package utilisateurs

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// tirerPIN tire un nouveau PIN technicien pour l'utilisateur connecté.
func tirerPIN(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	http.Error(w, "non disponible", http.StatusNotImplemented)
}

// choisirPIN enregistre le PIN choisi par l'utilisateur connecté.
func choisirPIN(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	http.Error(w, "non disponible", http.StatusNotImplemented)
}

// changerIdentifiant change l'identifiant court de l'utilisateur connecté.
func changerIdentifiant(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	http.Error(w, "non disponible", http.StatusNotImplemented)
}
