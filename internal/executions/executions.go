// Package executions lance les scripts depuis le hub (fiche d'un boîtier,
// fiche d'un script), suit leur avancement en direct, garde leur
// historique et leur sortie chiffrée, et reçoit les fichiers qu'ils
// déposent (relais_deposer), rangés selon la destination choisie.
//
// Droits : technicien du site du boîtier (ou admin), pour tout script
// signé, public client ou technicien. Lancer un script qui joint un
// équipement (besoin equipement ou console) ou qui prend un identifiant du
// coffre exige l'élévation (auth.ExigerElevation), comme ouvrir une
// console. Les secrets (identifiants, mots de passe) ne partent que dans
// execution.lancer : jamais en base, au journal ni dans la sortie gardée.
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

// Register monte /devices/{id}/scripts (et la lecture des interfaces et
// VLAN d'une connexion, …/reread), /scripts/{id}/runs/new,
// /executions et /executions/{id} ; écoute execution.* (dont
// execution.donnees : alertes et lectures), liste, execution.locale,
// fichier.pret et fichier.erreur ; clôt les exécutions qu'un hub arrêté a
// laissées en cours.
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
	mux.HandleFunc("GET /devices/{id}/scripts", h.pageScripts)
	mux.HandleFunc("GET /devices/{id}/scripts/{script}", h.pageFormulaire)
	mux.HandleFunc("POST /devices/{id}/scripts/{script}", auth.Droit(h.lancer, droits.ScriptsLancer))
	mux.HandleFunc("POST /devices/{id}/scripts/{script}/reread", auth.Droit(h.relireEquipement, droits.ScriptsLancer))
	mux.HandleFunc("POST /devices/{id}/terminal/{action}", auth.Droit(h.actionTerminal, droits.ScriptsLancer))
	mux.HandleFunc("GET /scripts/{id}/runs/new", h.pageChoixBoitier)
	mux.HandleFunc("GET /executions", h.pageHistorique)
	mux.HandleFunc("GET /executions/{exec}", h.pageExecution)
	mux.HandleFunc("GET /executions/{exec}/events", h.flux)
	mux.HandleFunc("POST /executions/{exec}/cancel", h.annuler)
	mux.HandleFunc("GET /executions/{exec}/files/{depot}", h.telechargerDepot)
	mux.HandleFunc("POST /executions/{exec}/files/{depot}", h.telechargerDepot) // jeton d'élévation dans le corps
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("executions: %s : %v", r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
