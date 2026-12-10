package notifications

import (
	"context"
	"embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// monterPages mounts /settings/notifications and /profile/notifications.
func monterPages(mux *http.ServeMux, d *app.Deps) {
	admin := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return gerer(func(w http.ResponseWriter, r *http.Request) { h(w, r, d) })
	}
	mux.HandleFunc("GET /settings/notifications", admin(func(w http.ResponseWriter, r *http.Request, d *app.Deps) {
		pageReglages(w, r, d, http.StatusOK, "", false, "")
	}))
	mux.HandleFunc("GET /settings/notifications/new", admin(func(w http.ResponseWriter, r *http.Request, d *app.Deps) {
		pageWebhook(w, r, d, Webhook{Type: typesWebhook[0]}, http.StatusOK, "", false)
	}))
	mux.HandleFunc("GET /settings/notifications/{id}", admin(func(w http.ResponseWriter, r *http.Request, d *app.Deps) {
		c, err := lireCible(r.Context(), d, idChemin(r))
		if refusWebhook(w, r, d, err, Webhook{}) {
			return
		}
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		pageWebhook(w, r, d, c.Webhook, http.StatusOK, "", false)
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
	mux.HandleFunc("GET /profile/notifications", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/account/preferences", http.StatusMovedPermanently)
	})
	mux.HandleFunc("POST /profile/notifications", func(w http.ResponseWriter, r *http.Request) { enregistrerAbonnements(w, r, d) })
}

// vueEvenement is an event checkbox.
type vueEvenement struct {
	Type        evenements.Type
	Libelle     string
	Coche       bool
	Obligatoire bool
}

// groupe is a set of checkboxes of the same audience.
type groupe struct {
	Titre      string
	Evenements []vueEvenement
}

// groupes files the events by audience (site, admin, account), in catalog
// order; garder filters, coche gives the state of each checkbox.
// Obligatoire is only marked for a user (see pageProfil): a webhook
// target chooses freely.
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

// evenementsDu reads the checked boxes of a form.
func evenementsDu(r *http.Request) []evenements.Type {
	var ts []evenements.Type
	for _, v := range r.PostForm["evenements"] {
		ts = append(ts, evenements.Type(v))
	}
	return ts
}

type vueWebhook struct {
	Webhook
	Libelle string // type displayed
	Groupes []groupe
}

// vueFiche is the data of a target's sheet (ID 0: new).
type vueFiche struct {
	vueWebhook
	Ancien string // recorded name, for the title
	Types  []string
	Ko     bool
}

type vueReglages struct {
	SMTP      ConfigSMTP
	MdpDefini bool
	Securites []string
	Webhooks  []vueWebhook
	Secret    string // secret of a created json target, displayed once
	Ko        bool
}

// pageWebhook displays the sheet of target wh (new if wh.ID is 0), with
// what was entered and a message (ko: error).
func pageWebhook(w http.ResponseWriter, r *http.Request, d *app.Deps, wh Webhook, code int, message string, ko bool) {
	ctx := r.Context()
	v := vueFiche{Types: typesWebhook, Ko: ko}
	if wh.ID != 0 {
		c, err := lireCible(ctx, d, wh.ID)
		if refusWebhook(w, r, d, err, Webhook{}) {
			return
		}
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.Ancien, wh.Type, wh.Actif = c.Nom, c.Type, c.Actif
	}
	v.Webhook, v.Libelle = wh, i18n.TC(ctx, "notifications.webhook.type."+wh.Type)
	v.Groupes = groupes(ctx, func(evenements.Definition) bool { return true },
		func(def evenements.Definition) bool { return slices.Contains(wh.Evenements, def.Type) })
	titre := v.Ancien
	if wh.ID == 0 {
		titre = i18n.TC(ctx, "notifications.webhook.new")
	}
	ui.Afficher(w, r, gabarits, "webhook", ui.Page{Code: code, Titre: titre, Nav: "reglages", Donnees: v, Message: message})
}

// pageReglages displays /settings/notifications with a message (ko:
// error) and, if needed, the secret of a created target.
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
	v := vueReglages{MdpDefini: c.MotDePasse != "", Securites: securites, Secret: secret, Ko: ko}
	c.MotDePasse = ""
	v.SMTP = c
	for _, wh := range ws {
		v.Webhooks = append(v.Webhooks, vueWebhook{Webhook: wh, Libelle: i18n.TC(ctx, "notifications.webhook.type."+wh.Type)})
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

// testerMail sends a test mail to the logged-in admin and displays the
// result.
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

// refusWebhook displays a refused target, its sheet redisplayed with what
// was entered; false if err is not one.
func refusWebhook(w http.ResponseWriter, r *http.Request, d *app.Deps, err error, saisi Webhook) bool {
	ctx := r.Context()
	switch {
	case errors.Is(err, ErrWebhookInconnu):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "notifications.webhook.unknown"))
	case errors.Is(err, ErrURLWebhook):
		pageWebhook(w, r, d, saisi, http.StatusBadRequest, i18n.TC(ctx, "notifications.webhook.url_refused"), true)
	case errors.Is(err, ErrWebhook):
		pageWebhook(w, r, d, saisi, http.StatusBadRequest, i18n.TC(ctx, "notifications.webhook.invalid"), true)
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
	wh := Webhook{Nom: r.PostFormValue("nom"), Type: r.PostFormValue("type"), Langue: i18n.LangueDe(ctx), Evenements: evenementsDu(r), Actif: true}
	_, secret, err := AjouterWebhook(ctx, d, app.UtilisateurDe(ctx), wh, strings.TrimSpace(r.PostFormValue("url")), r.PostFormValue("secret"))
	if !slices.Contains(typesWebhook, wh.Type) {
		wh.Type = typesWebhook[0]
	}
	if refusWebhook(w, r, d, err, wh) {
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
	wh := Webhook{ID: id, Nom: r.PostFormValue("nom"), Evenements: evenementsDu(r)}
	err := ModifierWebhook(ctx, d, app.UtilisateurDe(ctx), wh, strings.TrimSpace(r.PostFormValue("url")), r.PostFormValue("secret"))
	if refusWebhook(w, r, d, err, wh) {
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
	id := idChemin(r)
	err := f(ctx, d, app.UtilisateurDe(ctx), id)
	if refusWebhook(w, r, d, err, Webhook{ID: id}) {
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/notifications/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// testerWebhook sends a test message to the target and displays the
// result.
func testerWebhook(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id := idChemin(r)
	c, err := lireCible(ctx, d, id)
	if err == nil {
		err = TesterWebhook(ctx, d, id)
	}
	switch {
	case errors.Is(err, ErrWebhookInconnu):
		refusWebhook(w, r, d, err, Webhook{})
	case err != nil:
		// An HTTP client's error quotes the URL, which often carries a token:
		// only the cause is displayed.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		log.Printf("notifications: webhook de test : %v", err)
		pageWebhook(w, r, d, c.Webhook, http.StatusBadGateway, i18n.TC(ctx, "notifications.settings.test_failed", err.Error()), true)
	default:
		pageWebhook(w, r, d, c.Webhook, http.StatusOK, i18n.TC(ctx, "notifications.webhook.test_sent"), false)
	}
}

type vueProfil struct {
	Groupes []groupe
}

// CarteAbonnements returns the "Mes notifications par mail" card of Mon
// compte › Préférences: the events the logged-in user can receive by
// mail, checked according to their choice.
func CarteAbonnements(r *http.Request, d *app.Deps) (template.HTML, error) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	ab, err := Abonnements(ctx, d, u)
	if err != nil {
		return "", err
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
	return ui.Fragment(r, gabarits, "profil", "carte-abonnements", vueProfil{Groupes: gs})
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
	http.Redirect(w, r, "/account/preferences", http.StatusSeeOther)
}

// idChemin reads the path's {id} identifier; 0 if it is invalid.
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
