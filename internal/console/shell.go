package console

import (
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// redirigerShell sert l'ancienne page du shell : GET /devices/{id}/shell
// mène à l'onglet Terminal, shell choisi.
func redirigerShell(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "console.error.not_found"))
		return
	}
	http.Redirect(w, r, adresseTerminal(id, cShell), http.StatusMovedPermanently)
}
