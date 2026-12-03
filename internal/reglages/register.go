// Package reglages : réglages globaux poussés aux boîtiers. Au jalon 1,
// les boîtiers les stockent et les acquittent sans les appliquer.
package reglages

import (
	"embed"
	"log"
	"net/http"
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
	if d.Agents != nil {
		brancher(d)
		abonnerEtat(d)
	}
	mux.HandleFunc("GET /settings", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		e, err := lire(r.Context(), d)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		afficher(w, r, d, e, http.StatusOK, "")
	}))
	mux.HandleFunc("POST /settings", auth.Admin(func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) }))
	mux.HandleFunc("POST /settings/wifi/rotate", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { tournerWifi(w, r, d) })))
	mux.HandleFunc("POST /settings/wifi/management", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { changerWifiGestion(w, r, d) })))
	mux.HandleFunc("POST /devices/{id}/wifi", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { changerWifiBoitier(w, r, d) })))
}

// vuePage est la donnée de la page.
type vuePage struct {
	etat
	Applique    int
	Retard      string
	SourceCle   string
	Fuseaux     []string
	Application []ligneApplication
	NouveauMdp  string // mot de passe Wi‑Fi tiré, affiché une fois
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, e etat, code int, message string) {
	afficherAvec(w, r, d, e, code, message, "")
}

func afficherAvec(w http.ResponseWriter, r *http.Request, d *app.Deps, e etat, code int, message, nouveauMdp string) {
	ctx := r.Context()
	v := vuePage{etat: e, SourceCle: d.Cfg.SourceCle, Fuseaux: Fuseaux, NouveauMdp: nouveauMdp}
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
	ui.Afficher(w, r, pages, "reglages", ui.Page{Code: code, Titre: i18n.TC(ctx, "settings.title"), Nav: "reglages", Donnees: v, Message: message})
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
	valeurs, saisi, errs := valider(ctx, r.PostForm, e)
	if len(errs) > 0 {
		afficher(w, r, d, saisi, http.StatusBadRequest, strings.Join(errs, " ; "))
		return
	}
	if _, err := enregistrer(ctx, d, app.UtilisateurDe(ctx), valeurs, "settings.audit.updated"); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("reglages: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
