// Package reglages : réglages globaux poussés aux boîtiers. Au jalon 1,
// les boîtiers les stockent et les acquittent sans les appliquer.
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

// Register monte les routes du paquet et branche l'envoi des réglages à
// la connexion des boîtiers.
func Register(mux *http.ServeMux, d *app.Deps) {
	ui.FixerFuseau(Fuseau(context.Background(), d))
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
	mux.HandleFunc("POST /devices/{id}/wifi", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { changerWifiBoitier(w, r, d) })))
}

// CarteAgent rend la carte « Agent » de la page Boîtiers des réglages.
// Elle est posée par le paquet majagent, qui importe reglages ; nil, la
// page n'a pas de carte.
var CarteAgent func(r *http.Request, d *app.Deps) (template.HTML, error)

// vuePage est la donnée de la page.
type vuePage struct {
	etat
	Applique    int
	Parc        int // boîtiers non révoqués
	Retard      string
	Fuseaux     []string
	DelaisCle   []int
	Application []ligneApplication
	NouveauMdp  string // mot de passe Wi‑Fi tiré, affiché une fois
	Agent       template.HTML
}

// AfficherBoitiers affiche /settings/devices avec un message d'erreur
// (vide : aucun) ; le paquet majagent s'en sert pour ses refus.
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
	v := vuePage{etat: e, Fuseaux: Fuseaux, DelaisCle: DelaisCle, NouveauMdp: nouveauMdp}
	// Le compteur suit la version en base, pas celle d'un formulaire refusé.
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

// champsCartes sont les champs que chaque carte de /settings/devices
// envoie (champ carte) ; sans carte, le formulaire porte tout.
var champsCartes = map[string][]string{
	"wifi":    {cleWifiNom, cleWifiMdp},
	"systeme": {cleSSHMdp, cleWebReseau, cleFuseau, cleNTP, cleDNS, cleCleDelai},
	"agent":   {cleMajAgent},
}

// carte complète le formulaire d'une carte par les valeurs en base des
// champs qu'elle ne porte pas ; ok faux pour une carte inconnue.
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

// Politique rend la politique de mise à jour de l'agent (auto ou manuel).
func Politique(ctx context.Context, d *app.Deps) (string, error) {
	e, err := lire(ctx, d)
	return e.MajAgent, err
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("reglages: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
