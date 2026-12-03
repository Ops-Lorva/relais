package notifications

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// monterPages monte /settings/notifications et /profile/notifications.
func monterPages(mux *http.ServeMux, d *app.Deps) {
	admin := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return auth.Admin(func(w http.ResponseWriter, r *http.Request) { h(w, r, d) })
	}
	mux.HandleFunc("GET /settings/notifications", admin(func(w http.ResponseWriter, r *http.Request, d *app.Deps) {
		pageReglages(w, r, d, http.StatusOK, "", false, "")
	}))
	mux.HandleFunc("POST /settings/notifications", admin(enregistrerSMTP))
	mux.HandleFunc("POST /settings/notifications/test-mail", admin(testerMail))
	mux.HandleFunc("POST /settings/notifications/webhooks", admin(ajouterWebhook))
	mux.HandleFunc("POST /settings/notifications/webhooks/{id}", admin(modifierWebhook))
	mux.HandleFunc("POST /settings/notifications/webhooks/{id}/disable", admin(func(w http.ResponseWriter, r *http.Request, d *app.Deps) {
		changerEtat(w, r, d, DesactiverWebhook)
	}))
	mux.HandleFunc("POST /settings/notifications/webhooks/{id}/enable", admin(func(w http.ResponseWriter, r *http.Request, d *app.Deps) {
		changerEtat(w, r, d, ReactiverWebhook)
	}))
	mux.HandleFunc("POST /settings/notifications/webhooks/{id}/test", admin(testerWebhook))
	mux.HandleFunc("GET /profile/notifications", func(w http.ResponseWriter, r *http.Request) { pageProfil(w, r, d) })
	mux.HandleFunc("POST /profile/notifications", func(w http.ResponseWriter, r *http.Request) { enregistrerAbonnements(w, r, d) })
}

// vueEvenement est une case d'événement.
type vueEvenement struct {
	Type        evenements.Type
	Libelle     string
	Coche       bool
	Obligatoire bool
}

// groupe est un ensemble de cases d'une même audience.
type groupe struct {
	Titre      string
	Evenements []vueEvenement
}

// groupes range les événements par audience (site, admin, compte), dans
// l'ordre du catalogue ; garder filtre, coche dit l'état de chaque case.
// Obligatoire n'est marqué que pour un utilisateur (voir pageProfil) : une
// cible de webhook choisit librement.
func groupes(ctx context.Context, garder func(evenements.Definition) bool, coche func(evenements.Definition) bool) []groupe {
	audiences := []struct {
		cle string
		a   evenements.Audience
	}{{"site", evenements.AudienceSite}, {"admin", evenements.AudienceAdmin}, {"account", evenements.AudienceCompte}}
	var gs []groupe
	vus := map[evenements.Type]bool{}
	for _, a := range audiences {
		g := groupe{Titre: i18n.TC(ctx, "notifications.audience."+a.cle)}
		for _, def := range evenements.Catalogue {
			if vus[def.Type] || def.Audience&a.a == 0 || !garder(def) {
				continue
			}
			vus[def.Type] = true
			g.Evenements = append(g.Evenements, vueEvenement{Type: def.Type, Libelle: libelle(ctx, def.Type),
				Coche: coche(def)})
		}
		if len(g.Evenements) > 0 {
			gs = append(gs, g)
		}
	}
	return gs
}

func libelle(ctx context.Context, t evenements.Type) string {
	return i18n.TC(ctx, "notifications.events."+string(t))
}

// evenementsDu lit les cases cochées d'un formulaire.
func evenementsDu(r *http.Request) []evenements.Type {
	var ts []evenements.Type
	for _, v := range r.PostForm["evenements"] {
		ts = append(ts, evenements.Type(v))
	}
	return ts
}

// choixLangue est une langue de la liste, nommée dans sa propre langue.
type choixLangue struct {
	Code, Nom string
	Choisie   bool
}

// langues rend la liste des langues, choisie cochée.
func langues(choisie string) []choixLangue {
	var l []choixLangue
	for _, c := range i18n.Langues {
		l = append(l, choixLangue{c, i18n.T(c, "notifications.language.name"), c == choisie})
	}
	return l
}

type vueWebhook struct {
	Webhook
	Libelle string // type affiché
	Groupes []groupe
	Langues []choixLangue
}

type vueReglages struct {
	SMTP      ConfigSMTP
	MdpDefini bool
	Securites []string
	Types     []string
	Langues   []choixLangue
	Groupes   []groupe // formulaire d'ajout
	Webhooks  []vueWebhook
	Secret    string // secret d'une cible json créée, affiché une fois
	Ko        bool
}

// pageReglages affiche /settings/notifications avec un message (ko :
// erreur) et, au besoin, le secret d'une cible créée.
func pageReglages(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool, secret string) {
	ctx := r.Context()
	c, err := LireSMTP(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ws, err := ListerWebhooks(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v := vueReglages{MdpDefini: c.MotDePasse != "", Securites: securites, Types: typesWebhook, Secret: secret, Ko: ko}
	c.MotDePasse = ""
	v.SMTP = c
	// Les webhooks partent en anglais par défaut.
	v.Langues = langues("en")
	tous := func(evenements.Definition) bool { return true }
	v.Groupes = groupes(ctx, tous, func(evenements.Definition) bool { return false })
	for _, wh := range ws {
		v.Webhooks = append(v.Webhooks, vueWebhook{Webhook: wh, Libelle: i18n.TC(ctx, "notifications.webhook.type."+wh.Type), Langues: langues(wh.Langue),
			Groupes: groupes(ctx, tous, func(def evenements.Definition) bool { return slices.Contains(wh.Evenements, def.Type) })})
	}
	if secret != "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	ui.Afficher(w, r, gabarits, "reglages", ui.Page{Code: code, Titre: i18n.TC(ctx, "notifications.settings.title"), Nav: "reglages", Donnees: v, Message: message})
}

func enregistrerSMTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	port, _ := strconv.Atoi(strings.TrimSpace(r.PostFormValue("port")))
	c := ConfigSMTP{Hote: r.PostFormValue("hote"), Port: port, Securite: r.PostFormValue("securite"),
		Identifiant: r.PostFormValue("identifiant"), MotDePasse: r.PostFormValue("mot_de_passe"), Expediteur: r.PostFormValue("expediteur")}
	if err := EcrireSMTP(ctx, d, app.UtilisateurDe(ctx), c); errors.Is(err, ErrConfigSMTP) {
		pageReglages(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "notifications.settings.smtp.invalid"), true, "")
		return
	} else if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/notifications", http.StatusSeeOther)
}

// testerMail envoie un mail de test à l'admin connecté et affiche le
// résultat.
func testerMail(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	if !SMTPConfigure(ctx, d) {
		pageReglages(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "notifications.settings.smtp.unset"), true, "")
		return
	}
	if err := TesterSMTP(ctx, d, u.Email); err != nil {
		log.Printf("notifications: mail de test : %v", err)
		pageReglages(w, r, d, http.StatusBadGateway, i18n.TC(ctx, "notifications.settings.test_failed", err.Error()), true, "")
		return
	}
	pageReglages(w, r, d, http.StatusOK, i18n.TC(ctx, "notifications.settings.test_mail_sent", u.Email), false, "")
}

// refusWebhook affiche une cible refusée ; faux si err n'en est pas une.
func refusWebhook(w http.ResponseWriter, r *http.Request, d *app.Deps, err error) bool {
	ctx := r.Context()
	switch {
	case errors.Is(err, ErrWebhookInconnu):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "notifications.webhook.unknown"))
	case errors.Is(err, ErrURLWebhook):
		pageReglages(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "notifications.webhook.url_refused"), true, "")
	case errors.Is(err, ErrWebhook):
		pageReglages(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "notifications.webhook.invalid"), true, "")
	default:
		return false
	}
	return true
}

func ajouterWebhook(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "notifications.webhook.invalid"))
		return
	}
	wh := Webhook{Nom: r.PostFormValue("nom"), Type: r.PostFormValue("type"), Langue: r.PostFormValue("langue"), Evenements: evenementsDu(r), Actif: true}
	_, secret, err := AjouterWebhook(ctx, d, app.UtilisateurDe(ctx), wh, strings.TrimSpace(r.PostFormValue("url")), r.PostFormValue("secret"))
	if refusWebhook(w, r, d, err) {
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if secret != "" {
		pageReglages(w, r, d, http.StatusOK, "", false, secret)
		return
	}
	http.Redirect(w, r, "/settings/notifications", http.StatusSeeOther)
}

func modifierWebhook(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id := idChemin(r)
	if err := r.ParseForm(); err != nil || id == 0 {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "notifications.webhook.unknown"))
		return
	}
	wh := Webhook{ID: id, Nom: r.PostFormValue("nom"), Langue: r.PostFormValue("langue"), Evenements: evenementsDu(r)}
	err := ModifierWebhook(ctx, d, app.UtilisateurDe(ctx), wh, strings.TrimSpace(r.PostFormValue("url")), r.PostFormValue("secret"))
	if refusWebhook(w, r, d, err) {
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/notifications", http.StatusSeeOther)
}

func changerEtat(w http.ResponseWriter, r *http.Request, d *app.Deps, f func(context.Context, *app.Deps, *app.Utilisateur, int64) error) {
	ctx := r.Context()
	err := f(ctx, d, app.UtilisateurDe(ctx), idChemin(r))
	if refusWebhook(w, r, d, err) {
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/notifications", http.StatusSeeOther)
}

// testerWebhook envoie un message de test à la cible et affiche le
// résultat.
func testerWebhook(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	err := TesterWebhook(ctx, d, idChemin(r))
	switch {
	case errors.Is(err, ErrWebhookInconnu):
		refusWebhook(w, r, d, err)
	case err != nil:
		// L'erreur d'un client HTTP cite l'URL, qui porte souvent un jeton :
		// seule la cause est affichée.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		log.Printf("notifications: webhook de test : %v", err)
		pageReglages(w, r, d, http.StatusBadGateway, i18n.TC(ctx, "notifications.settings.test_failed", err.Error()), true, "")
	default:
		pageReglages(w, r, d, http.StatusOK, i18n.TC(ctx, "notifications.webhook.test_sent"), false, "")
	}
}

type vueProfil struct {
	Groupes []groupe
}

// pageProfil affiche les événements que l'utilisateur connecté peut
// recevoir par mail, cochés selon son choix.
func pageProfil(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	ab, err := Abonnements(ctx, d, u)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	etat := map[evenements.Type]bool{}
	for _, a := range ab {
		etat[a.Type] = a.Actif
	}
	gs := groupes(ctx, func(def evenements.Definition) bool { _, ok := etat[def.Type]; return ok },
		func(def evenements.Definition) bool { return etat[def.Type] || def.Obligatoire })
	for _, g := range gs {
		for i := range g.Evenements {
			def, _ := evenements.Definir(g.Evenements[i].Type)
			g.Evenements[i].Obligatoire = def.Obligatoire
		}
	}
	ui.Afficher(w, r, gabarits, "profil", ui.Page{Titre: i18n.TC(ctx, "notifications.profile.title"), Nav: "profil", Donnees: vueProfil{Groupes: gs}})
}

func enregistrerAbonnements(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "ui.error.internal"))
		return
	}
	if err := EcrireAbonnements(ctx, d, app.UtilisateurDe(ctx), evenementsDu(r)); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/profile/notifications", http.StatusSeeOther)
}

// idChemin lit l'identifiant {id} du chemin ; 0 s'il est invalide.
func idChemin(r *http.Request) int64 {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("notifications: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
