// Package web is the box's local web page, served by the agent: HTTP on
// the management Wi‑Fi, HTTPS on eth0 (the box's certificate). Client
// mode without login; technician mode by identifier then PIN. Same style
// sheet as the hub (internal/statique). Everything goes through
// local.Service. Tasks 10 (base, client) and 11 (technician pages).
package web

import (
	"net/http"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// appli is the state shared by the pages.
type appli struct {
	s        local.Service
	dossier  string // agent state: web/cert.pem, web/cle.pem
	sessions *sessions
	cert     certificat
	scripts  *pageScripts // followed executions, lists read (scripts.go)
}

func nouvelleAppli(s local.Service, dossier string) *appli {
	a := &appli{s: s, dossier: dossier, sessions: nouvellesSessions()}
	a.sessions.delaiCle = func() time.Duration { return time.Duration(s.Reglages().CleDelai) * time.Minute }
	return a
}

// Nouveau returns the handler of the local web page. A request without an
// arrival interface (see Servir) is taken as coming from the management
// Wi‑Fi.
func Nouveau(s local.Service, dossier string) http.Handler {
	return nouvelleAppli(s, dossier).gestionnaire()
}

// gestionnaire mounts the pages: those of client mode (monterClient); any
// other route is a technician page (monterTechnicien), which requires a
// session.
func (a *appli) gestionnaire() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", statique.Handler())
	monterClient(mux, a)
	tech := http.NewServeMux()
	monterTechnicien(tech, a)
	mux.Handle("/", a.exigerTechnicien(tech))
	return a.entetes(a.avecSession(mux))
}
