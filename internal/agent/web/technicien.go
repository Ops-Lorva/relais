package web

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/agent/local"
)

// statiqueAgent porte les scripts propres aux pages technicien. /static/
// est celui du hub (internal/statique) : les scripts de l'agent sont
// servis avec leur page, derrière la session.
//
//go:embed static/outils.js
var statiqueAgent embed.FS

// monterTechnicien monte les pages du mode technicien : réseau, console,
// fichiers, outils, scripts. Le gestionnaire les sert derrière exigerTechnicien.
func monterTechnicien(mux *http.ServeMux, a *appli) {
	sous, _ := fs.Sub(statiqueAgent, "static")
	mux.Handle("GET /outils/outils.js", http.StripPrefix("/outils/", http.FileServerFS(sous)))
	monterReseau(mux, a)
	monterConsole(mux, a)
	monterFichiers(mux, a)
	monterOutils(mux, a)
	monterScriptsTechnicien(mux, a)
}

// technicien passe à h le technicien de la session ; sans lui (ne devrait
// pas arriver derrière exigerTechnicien), vers la connexion.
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
