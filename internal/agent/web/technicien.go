package web

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agent/local"
)

// statiqueAgent holds the scripts specific to the technician pages.
// /static/ is the hub's (internal/statique): the agent's scripts are
// served with their page, behind the session.
//
//go:embed static/outils.js
var statiqueAgent embed.FS

// monterTechnicien mounts the technician-mode pages: network, console,
// files, tools, scripts. The handler serves them behind exigerTechnicien.
func monterTechnicien(mux *http.ServeMux, a *appli) {
	sous, _ := fs.Sub(statiqueAgent, "static")
	mux.Handle("GET /outils/outils.js", http.StripPrefix("/outils/", http.FileServerFS(sous)))
	monterReseau(mux, a)
	monterConsole(mux, a)
	monterFichiers(mux, a)
	monterOutils(mux, a)
	monterScriptsTechnicien(mux, a)
}

// technicien passes h the session's technician; without one (should not
// happen behind exigerTechnicien), to login.
func technicien(h func(w http.ResponseWriter, r *http.Request, id local.Identite)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identiteDe(r.Context())
		if !ok {
			versConnexion(w, r)
			return
		}
		h(w, r, id)
	}
}

func octets(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f Gio", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f Mio", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f kio", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d o", n)
}
