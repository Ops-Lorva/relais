// Package outils lance les outils d'un boîtier depuis sa fiche (ping,
// traceroute, DNS, scan, capture), relaie leur sortie et garde sur le hub,
// chiffrés au repos, les captures et les résultats de scan.
//
// Droits : technicien du site du boîtier (ou admin), comme la console.
// Lancer ou télécharger une capture exige en plus l'élévation
// (auth.ExigerElevation) : elle donne accès au trafic du client, comme une
// console. Ping, traceroute, DNS et scan n'en demandent pas. Lancement,
// arrêt et téléchargement sont journalisés.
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

// Register monte les pages des outils (/devices/{id}/tools), écoute les
// messages outil.* des boîtiers et clôt les exécutions qu'un hub arrêté a
// laissées en cours.
func Register(mux *http.ServeMux, d *app.Deps) {
	h := nouveauHub(d)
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
	mux.HandleFunc("POST /devices/{id}/tools/runs/{run}/capture", auth.Droit(auth.ExigerElevation(d, h.telecharger), droits.OutilsLancer)) // jeton dans le corps
}

// Erreurs posées par le hub sur une exécution (colonne erreur) : clés de
// traduction, les autres erreurs viennent du boîtier telles quelles.
const (
	erreurDelai      = "tools.end.timeout"
	erreurInterrompu = "tools.end.interrupted"
	erreurHorsLigne  = "tools.end.offline"
)

// delaiMax est la durée au-delà de laquelle le hub clôt une exécution
// sans fin (boîtier perdu) et demande son arrêt ; remplacée par les tests.
var delaiMax = func(typ string, params map[string]string) time.Duration {
	switch typ {
	case agentproto.OutilCapture:
		// Durée de la capture, plus le téléversement de 200 Mio au plus.
		return time.Duration(atoi(params["duree"]))*time.Second + 20*time.Minute
	case agentproto.OutilScan:
		return 30 * time.Minute
	}
	return 5 * time.Minute
}
