// Package reglages: global settings pushed to the boxes. At milestone 1,
// the boxes store and acknowledge them without applying them.
package reglages

import (
	"context"
	"embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabarits embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var pages = ui.Analyser(gabarits, "gabarits/*.html")

// Register mounts the package's routes and plugs in the sending of the
// settings at the boxes' connection.
func Register(mux *http.ServeMux, d *app.Deps) {
	ui.FixerFuseau(Fuseau(context.Background(), d))
	appliquerElevation(context.Background(), d)
	if d.Agents != nil {
		brancher(d)
		abonnerEtat(d)
	}
	mux.HandleFunc("GET /settings", gerer(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/devices", http.StatusMovedPermanently)
	}))
	mux.HandleFunc("GET /settings/devices", gerer(func(w http.ResponseWriter, r *http.Request) {
		AfficherBoitiers(w, r, d, http.StatusOK, "")
	}))
	mux.HandleFunc("POST /settings", gerer(func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) }))
	mux.HandleFunc("POST /settings/wifi/rotate", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { tournerWifi(w, r, d) })))
	mux.HandleFunc("POST /settings/wifi/management", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { changerWifiGestion(w, r, d) })))
	mux.HandleFunc("POST /settings/hub/timezone", gerer(func(w http.ResponseWriter, r *http.Request) { changerFuseauHub(w, r, d) }))
	mux.HandleFunc("POST /settings/elevation", gerer(auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) { changerElevation(w, r, d) })))
	mux.HandleFunc("POST /devices/{id}/wifi", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { changerWifiBoitier(w, r, d) })))
}

// CarteAgent renders the "Agent" card of the settings' Boîtiers page. It
// is set by the majagent package, which imports reglages; nil, the page
// has no card.
var CarteAgent func(r *http.Request, d *app.Deps) (template.HTML, error)

// vuePage is the page's data.
type vuePage struct {
	etat
	Applique    int
	Parc        int // non-revoked boxes
	Retard      string
	Fuseaux     []string
	FuseauHub   string   // hub zone of the notifications, "" for the server's
	FuseauxHub  []string // offered hub zones
	Serveur     string   // the server's zone, as shown in the menu
	DelaisCle   []int
	Elevations  []choixElevation
	Application []ligneApplication
	NouveauMdp  string // drawn Wi‑Fi password, displayed once
	Agent       template.HTML
}

// AfficherBoitiers displays /settings/devices with an error message
// (empty: none); the majagent package uses it for its refusals.
func AfficherBoitiers(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	e, err := lire(r.Context(), d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	afficher(w, r, d, e, code, message)
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, e etat, code int, message string) {
	afficherAvec(w, r, d, e, code, message, "")
}

func afficherAvec(w http.ResponseWriter, r *http.Request, d *app.Deps, e etat, code int, message, nouveauMdp string) {
	ctx := r.Context()
	v := vuePage{etat: e, Fuseaux: Fuseaux, FuseauHub: fuseauHub(ctx, d), FuseauxHub: FuseauxHub, Serveur: fuseauServeur(),
		DelaisCle: DelaisCle, Elevations: choixElevations(ctx), NouveauMdp: nouveauMdp}
	// The counter follows the version in the database, not that of a refused
	// form.
	courante, err := lire(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var retard []string
	if v.Applique, retard, err = application(ctx, d, courante.Version); err != nil {
		erreurInterne(w, r, err)
		return
	}
	v.Retard = strings.Join(retard, ", ")
	if v.Application, err = lignesApplication(ctx, d, courante.Version); err != nil {
		erreurInterne(w, r, err)
		return
	}
	v.Parc = len(v.Application)
	if CarteAgent != nil {
		if v.Agent, err = CarteAgent(r, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, pages, "reglages", ui.Page{Code: code, Titre: i18n.TC(ctx, "ui.nav.settings"), Nav: "reglages", Donnees: v, Message: message})
}

func modifier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.form"))
		return
	}
	e, err := lire(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	f, ok := carte(r.PostForm, e)
	if !ok {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.form"))
		return
	}
	valeurs, saisi, errs := valider(ctx, f, e)
	if len(errs) > 0 {
		afficher(w, r, d, saisi, http.StatusBadRequest, strings.Join(errs, " ; "))
		return
	}
	if _, err := enregistrer(ctx, d, app.UtilisateurDe(ctx), valeurs, "settings.audit.updated"); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/devices", http.StatusSeeOther)
}

// champsCartes are the fields each card of /settings/devices sends (carte
// field); without a card, the form carries everything.
var champsCartes = map[string][]string{
	"wifi":    {cleWifiNom, cleWifiMdp},
	"systeme": {cleSSHMdp, cleWebReseau, cleFuseau, cleNTP, cleDNS, cleCleDelai},
	"agent":   {cleMajAgent},
}

// carte completes a card's form with the database values of the fields it
// does not carry; ok false for an unknown card.
func carte(f url.Values, e etat) (url.Values, bool) {
	nom := f.Get("carte")
	if nom == "" {
		return f, true
	}
	champs, ok := champsCartes[nom]
	if !ok {
		return nil, false
	}
	ssh := "0"
	if e.SSHMdp {
		ssh = "1"
	}
	c := url.Values{cleWifiNom: {e.WifiNom}, cleSSHMdp: {ssh}, cleWebReseau: {e.WebReseauClient}, cleMajAgent: {e.MajAgent},
		cleFuseau: {e.Fuseau}, cleNTP: {e.NTP}, cleDNS: {e.DNSSecours}, cleCleDelai: {strconv.Itoa(e.CleDelai)}}
	for _, k := range champs {
		c[k] = f[k]
	}
	return c, true
}

// Politique returns the agent's update policy (auto or manual).
func Politique(ctx context.Context, d *app.Deps) (string, error) {
	e, err := lire(ctx, d)
	return e.MajAgent, err
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("reglages: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
