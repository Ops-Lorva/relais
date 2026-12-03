// Package sessions : sessions de terminal enregistrées, liste et relecture.
package sessions

import (
	"embed"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// Register monte les routes du paquet.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	mux.HandleFunc("GET /sessions", avec(pageListe))
	mux.HandleFunc("GET /sessions/{id}", avec(pageRelecture))
	mux.HandleFunc("GET /sessions/{id}/cast", avec(cast))
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("sessions: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, "Erreur interne")
}
