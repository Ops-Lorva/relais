// Package web assembles the hub's router: static files, health,
// authentication, the boxes' gateway and the feature packages.
package web

import (
	"net/http"
	"strings"

	"github.com/Ops-Lorva/relais/internal/anciennes"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bastion"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/boitiers"
	"github.com/Ops-Lorva/relais/internal/clirequests"
	"github.com/Ops-Lorva/relais/internal/configs"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/console"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/ecranweb"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/majagent"
	"github.com/Ops-Lorva/relais/internal/mcp"
	"github.com/Ops-Lorva/relais/internal/modeles"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/operations"
	"github.com/Ops-Lorva/relais/internal/outils"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/sauvegardes"
	"github.com/Ops-Lorva/relais/internal/scripts"
	"github.com/Ops-Lorva/relais/internal/sessions"
	"github.com/Ops-Lorva/relais/internal/sites"
	"github.com/Ops-Lorva/relais/internal/sources"
	"github.com/Ops-Lorva/relais/internal/tunnel"
	"github.com/Ops-Lorva/relais/internal/ui"
	"github.com/Ops-Lorva/relais/internal/utilisateurs"
)

const csp = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'"

// Nouveau returns the handler of the web port. All of /agent/v1 is served
// there as on the agents' port, for the boxes that go through the public
// URL, outside the session middleware: the agent token authenticates it.
func Nouveau(d *app.Deps, p *passerelle.Passerelle) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/static/", ui.Statique())
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	auth.Monter(mux, d)
	p.Register(mux)
	for _, register := range []func(*http.ServeMux, *app.Deps){
		console.Register,
		ecranweb.Register,
		boitiers.Register,
		connexions.Register,
		sites.Register,
		utilisateurs.Register,
		bibliotheque.Register,
		scripts.Register,
		reglages.Register,
		sessions.Register,
		tunnel.Register,
		bastion.Register,
		notifications.Register,
		sources.Register,
		modeles.Register,
		sauvegardes.Register,
		profils.Register,
		outils.Register,
		identifiants.Register,
		docsite.Register,
		publication.Register,
		executions.Register,
		majagent.Register,
		configs.Register,
		anciennes.Register,
		operations.Register,
		mcp.Register,
		clirequests.Register,
	} {
		register(mux, d)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/devices", http.StatusSeeOther)
	})
	agents, site := p.HandlerAgents(), auth.Middleware(d, mux)
	return enTetes(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/v1" || strings.HasPrefix(r.URL.Path, "/agent/v1/") {
			agents.ServeHTTP(w, r)
			return
		}
		site.ServeHTTP(w, r)
	}))
}

func enTetes(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		h.ServeHTTP(w, r)
	})
}
