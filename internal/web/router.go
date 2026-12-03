// Package web assemble le routeur du hub : fichiers statiques, santé,
// authentification, passerelle des boîtiers et paquets de fonctionnalité.
package web

import (
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/boitiers"
	"github.com/Ops-Lorva/relais/internal/console"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/scripts"
	"github.com/Ops-Lorva/relais/internal/sessions"
	"github.com/Ops-Lorva/relais/internal/sites"
	"github.com/Ops-Lorva/relais/internal/ui"
	"github.com/Ops-Lorva/relais/internal/utilisateurs"
)

const csp = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'"

// Nouveau rend le gestionnaire du port web. /agent/v1 y est servi comme
// sur le port des agents, pour les boîtiers qui passent par l'URL publique.
func Nouveau(d *app.Deps, p *passerelle.Passerelle) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/static/", ui.Statique())
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	auth.Monter(mux, d)
	p.Register(mux)
	mux.Handle("/agent/v1", p.HandlerAgents())
	for _, register := range []func(*http.ServeMux, *app.Deps){
		console.Register,
		boitiers.Register,
		sites.Register,
		utilisateurs.Register,
		bibliotheque.Register,
		scripts.Register,
		reglages.Register,
		sessions.Register,
	} {
		register(mux, d)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/devices", http.StatusSeeOther)
	})
	return enTetes(auth.Middleware(d, mux))
}

func enTetes(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		h.ServeHTTP(w, r)
	})
}
