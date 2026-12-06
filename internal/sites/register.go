// Package sites : sites, leurs groupes, leurs boîtiers, fichiers,
// profils réseau, identifiants et accès.
package sites

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
)

// Register monte les routes du paquet.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	mux.HandleFunc("GET /sites", avec(liste))
	mux.HandleFunc("GET /sites/search", gerer(avec(rechercher)))
	mux.HandleFunc("GET /sites/new", gerer(avec(pageNouveau)))
	mux.HandleFunc("POST /sites/new", gerer(avec(creer)))
	mux.HandleFunc("GET /sites/groups", gerer(avec(listeGroupes)))
	mux.HandleFunc("POST /sites/groups", gerer(avec(creerGroupe)))
	mux.HandleFunc("GET /sites/{id}", avec(voir))
	mux.HandleFunc("GET /sites/{id}/edit", gerer(avec(pageModifier)))
	mux.HandleFunc("POST /sites/{id}/edit", gerer(avec(enregistrer)))
	mux.HandleFunc("POST /sites/{id}/files", auth.ElevationSiJeton(d, avec(deposer)))
	mux.HandleFunc("POST /sites/{id}/files/{fid}/send", envoyerVers(d))
	// /sites/groups/{gid}, /sites/groups/new, /sites/groups/{gid}/retire et
	// les onglets du site : voir routesSites.
	get, post, retire := routesSites(d)
	mux.HandleFunc("GET /sites/{id}/{x}", get)
	mux.HandleFunc("POST /sites/{id}/{x}", post)
	mux.HandleFunc("POST /sites/{id}/{x}/{y}", retire)
}
