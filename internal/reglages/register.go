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
	mux.HandleFunc("POST /settings/wifi-password", auth.Admin(func(w http.ResponseWriter, r *http.Request) { changerMotDePasse(w, r, d) }))
}

// vuePage est la donnée de la page.
type vuePage struct {
	etat
	Applique   int
	Retard     string
	Verrouille bool
	SourceCle  string
	Fuseaux    []string
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, e etat, code int, message string) {
	ctx := r.Context()
	v := vuePage{etat: e, SourceCle: d.Cfg.SourceCle, Fuseaux: Fuseaux}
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
	if v.Verrouille, err = tunnelVerrouille(ctx, d); err != nil {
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
	verrou, err := tunnelVerrouille(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	valeurs, saisi, errs := valider(ctx, r.PostForm, e, verrou)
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

func changerMotDePasse(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	mdp, err := motDePasse()
	if err == nil {
		_, err = enregistrer(r.Context(), d, app.UtilisateurDe(r.Context()), map[string]string{cleWifiMdp: mdp}, "settings.audit.wifi_password_changed")
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("reglages: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
