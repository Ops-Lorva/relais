// Package boitiers : parc, fiche boîtier, déplacement et ajout d'un
// boîtier par code d'appairage.
package boitiers

import (
	"embed"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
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
	mux.HandleFunc("GET /devices", avec(pageParc))
	mux.HandleFunc("GET /devices/new", auth.Admin(avec(pageAjouter)))
	mux.HandleFunc("POST /devices/new", auth.Admin(avec(ajouter)))
	mux.HandleFunc("GET /devices/{id}", avec(pageFiche))
	mux.HandleFunc("POST /devices/{id}/site", auth.Admin(avec(deplacer)))
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("boitiers: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, "Erreur interne")
}
