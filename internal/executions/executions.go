// Package executions launches the scripts from the hub (a box's sheet, a
// script's sheet), follows their progress live, keeps their history and
// their encrypted output, and receives the files they drop
// (relais_deposer), filed according to the chosen destination.
//
// Rights: technician of the box's site (or admin), for any signed script,
// customer-public or technician. Launching a script that reaches a device
// (need equipement or console) or that takes a vault credential requires
// elevation (auth.ExigerElevation), like opening a console. The secrets
// (credentials, passwords) only go out in execution.lancer: never in the
// database, the log nor the kept output.
package executions

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"net/http"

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

//go:embed static/execution.js
var statiqueFS embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// Register mounts /devices/{id}/scripts (and the read of a connection's
// interfaces and VLANs, …/reread), /scripts/{id}/runs/new, /executions
// and /executions/{id}; listens to execution.* (including
// execution.donnees: alerts and reads), liste, execution.locale,
// fichier.pret and fichier.erreur; closes the executions a stopped hub
// left in progress.
func Register(mux *http.ServeMux, d *app.Deps) {
	h := nouveauHub(d)
	monter(d, h)
	if err := h.clore(context.Background()); err != nil {
		log.Printf("executions: exécutions interrompues : %v", err)
	}
	d.Agents.SurMessage(agentproto.TExecutionEtat, h.recevoirEtat)
	d.Agents.SurMessage(agentproto.TExecutionSortie, h.recevoirSortie)
	d.Agents.SurMessage(agentproto.TExecutionFin, h.recevoirFin)
	d.Agents.SurMessage(agentproto.TExecutionLocale, h.recevoirLocale)
	d.Agents.SurMessage(agentproto.TExecutionDonnees, h.recevoirDonnees)
	d.Agents.SurMessage(agentproto.TListe, h.recevoirListe)
	d.Agents.SurMessage(agentproto.TFichierPret, h.recevoirFichierPret)
	d.Agents.SurMessage(agentproto.TFichierErreur, h.recevoirFichierErreur)

	sous, _ := fs.Sub(statiqueFS, "static")
	mux.Handle("GET /executions/execution.js", http.StripPrefix("/executions/", http.FileServerFS(sous)))
	// The Scripts tab is scripts.lancer's: without it, 403.
	mux.HandleFunc("GET /devices/{id}/scripts", auth.Droit(h.pageScripts, droits.ScriptsLancer))
	mux.HandleFunc("GET /devices/{id}/scripts/{script}", auth.Droit(h.pageFormulaire, droits.ScriptsLancer))
	mux.HandleFunc("POST /devices/{id}/scripts/{script}", auth.Droit(h.lancer, droits.ScriptsLancer))
	mux.HandleFunc("POST /devices/{id}/scripts/{script}/reread", auth.Droit(h.relireEquipement, droits.ScriptsLancer))
	mux.HandleFunc("POST /devices/{id}/terminal/{action}", auth.Droit(h.actionTerminal, droits.ScriptsLancer))
	mux.HandleFunc("GET /scripts/{id}/runs/new", h.pageChoixBoitier)
	mux.HandleFunc("GET /executions", h.pageHistorique)
	mux.HandleFunc("GET /executions/{exec}", h.pageExecution)
	mux.HandleFunc("GET /executions/{exec}/events", h.flux)
	mux.HandleFunc("POST /executions/{exec}/cancel", h.annuler)
	mux.HandleFunc("GET /executions/{exec}/files/{depot}", h.telechargerDepot)
	mux.HandleFunc("POST /executions/{exec}/files/{depot}", h.telechargerDepot) // elevation token in the body
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("executions: %s : %v", r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
