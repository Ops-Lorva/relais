// Package sites : sites, leurs groupes, leurs boîtiers, fichiers,
// profils réseau, identifiants et accès.
package sites

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Register monte les routes du paquet.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	mux.HandleFunc("GET /sites", avec(liste))
	mux.HandleFunc("GET /sites/search", auth.Admin(avec(rechercher)))
	mux.HandleFunc("GET /sites/new", auth.Admin(avec(pageNouveau)))
	mux.HandleFunc("POST /sites/new", auth.Admin(avec(creer)))
	mux.HandleFunc("GET /sites/groups", auth.Admin(avec(listeGroupes)))
	mux.HandleFunc("POST /sites/groups", auth.Admin(avec(creerGroupe)))
	mux.HandleFunc("GET /sites/{id}", avec(voir))
	mux.HandleFunc("GET /sites/{id}/edit", auth.Admin(avec(pageModifier)))
	mux.HandleFunc("POST /sites/{id}/edit", auth.Admin(avec(enregistrer)))
	// /sites/groups/{gid}, /sites/groups/new, /sites/groups/{gid}/retire et
	// les onglets du site : voir routesSites.
	get, post, retire := routesSites(d)
	mux.HandleFunc("GET /sites/{id}/{x}", get)
	mux.HandleFunc("POST /sites/{id}/{x}", post)
	mux.HandleFunc("POST /sites/{id}/{x}/{y}", retire)
}

// ongletSite sert GET /sites/{id}/{x} hors groupes.
func ongletSite(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sites.error.not_found"))
}
