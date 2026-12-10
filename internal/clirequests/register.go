package clirequests

import (
	"embed"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// Register prepares the executor (Mount) and mounts the pages of the
// command requests, in Activity.
func Register(mux *http.ServeMux, d *app.Deps) {
	Mount(d)
	with := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	mux.HandleFunc("GET /activity/requests", with(pageList))
	mux.HandleFunc("GET /activity/requests/{id}", with(pageRequest))
	mux.HandleFunc("POST /activity/requests/{id}/commands", with(exactCommands))
	mux.HandleFunc("POST /activity/requests/{id}/approve", with(approve))
	mux.HandleFunc("POST /activity/requests/{id}/refuse", with(refuse))
}
