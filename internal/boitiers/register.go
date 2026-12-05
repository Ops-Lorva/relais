// Package boitiers : parc, fiche boîtier, déplacement et ajout d'un
// boîtier par code d'appairage.
package boitiers

import (
	"embed"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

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
	connexions.AfficherFiche = func(w http.ResponseWriter, r *http.Request, id int64, code int, message string, saisie map[string]string) {
		afficherFiche(w, r, d, id, code, message, saisie)
	}
	mux.HandleFunc("GET /devices/{id}/history", avec(pageHistorique))
	mux.HandleFunc("POST /devices/{id}/site", auth.Admin(avec(deplacer)))
	mux.HandleFunc("POST /devices/{id}/revoke", auth.Admin(avec(revoquer)))
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("boitiers: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
