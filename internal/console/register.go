// Package console : console série dans le navigateur, une seule personne
// au clavier, et enregistrement chiffré des sessions en asciicast v2.
package console

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Register monte les routes du paquet.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /ws/terminal", terminal(NouvellesSalles(d)))
}
