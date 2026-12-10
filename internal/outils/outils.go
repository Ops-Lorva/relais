// Package outils launches a box's tools from its sheet (ping, traceroute,
// DNS, scan, capture), relays their output and keeps on the hub,
// encrypted at rest, the captures and the scan results.
//
// Rights: technician of the box's site (or admin), like the console.
// Launching or downloading a capture additionally requires elevation
// (auth.ExigerElevation): it gives access to the customer's traffic, like
// a console. Ping, traceroute, DNS and scan do not ask for it. Launch,
// stop and download are logged.
package outils

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"net/http"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

//go:embed static/outils.js
var statiqueFS embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// Register mounts the tools pages (/devices/{id}/tools), listens to the
// boxes' outil.* messages and closes the executions a stopped hub left in
// progress.
func Register(mux *http.ServeMux, d *app.Deps) {
	h := nouveauHub(d)
	hubs.Store(d, h)
	if err := h.clore(context.Background()); err != nil {
		log.Printf("outils: exécutions interrompues : %v", err)
	}
	d.Agents.SurMessage(agentproto.TOutilLigne, h.recevoirLigne)
	d.Agents.SurMessage(agentproto.TOutilFin, h.recevoirFin)

	sous, _ := fs.Sub(statiqueFS, "static")
	mux.Handle("GET /tools/outils.js", http.StripPrefix("/tools/", http.FileServerFS(sous)))
	mux.HandleFunc("GET /devices/{id}/tools", auth.Droit(h.page, droits.OutilsLancer))
	mux.HandleFunc("POST /devices/{id}/tools/{outil}", auth.Droit(h.lancer, droits.OutilsLancer))
	mux.HandleFunc("GET /devices/{id}/tools/runs/{run}", auth.Droit(h.resultat, droits.OutilsLancer))
	mux.HandleFunc("GET /devices/{id}/tools/runs/{run}/events", auth.Droit(h.flux, droits.OutilsLancer))
	mux.HandleFunc("POST /devices/{id}/tools/runs/{run}/stop", auth.Droit(h.arreter, droits.OutilsLancer))
	mux.HandleFunc("GET /devices/{id}/tools/runs/{run}/capture", auth.Droit(auth.ExigerElevation(d, h.telecharger), droits.OutilsLancer))
	mux.HandleFunc("POST /devices/{id}/tools/runs/{run}/capture", auth.Droit(auth.ExigerElevation(d, h.telecharger), droits.OutilsLancer)) // token in the body
}

// Errors set by the hub on an execution (erreur column): translation
// keys, the other errors come from the box as is.
const (
	erreurDelai      = "tools.end.timeout"
	erreurInterrompu = "tools.end.interrupted"
	erreurHorsLigne  = "tools.end.offline"
)

// delaiMax is the duration beyond which the hub closes an execution
// without an end (box lost) and asks for its stop; replaced by the tests.
var delaiMax = func(typ string, params map[string]string) time.Duration {
	switch typ {
	case agentproto.OutilCapture:
		// Capture duration, plus the upload of 200 MiB at most.
		return time.Duration(atoi(params["duree"]))*time.Second + 20*time.Minute
	case agentproto.OutilScan:
		return 30 * time.Minute
	}
	return 5 * time.Minute
}
