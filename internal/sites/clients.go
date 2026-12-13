package sites

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
	"github.com/Ops-Lorva/relais/internal/utilisateurs"
)

// The Clients section of the Accès tab: client accounts are invited,
// removed from the site, disabled and reactivated there, with the right
// to manage the accounts (utilisateurs.gerer).

// routesClients mounts the Clients section's actions.
func routesClients(mux *http.ServeMux, d *app.Deps) {
	gererComptes := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return auth.Droit(func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }, droits.UtilisateursGerer)
	}
	mux.HandleFunc("POST /sites/{id}/clients", gererComptes(inviterClient))
	mux.HandleFunc("POST /sites/{id}/clients/{uid}/revoke", gererComptes(retirerClient))
	mux.HandleFunc("POST /sites/{id}/clients/{uid}/disable", gererComptes(func(w http.ResponseWriter, r *http.Request, d *app.Deps) { etatClient(w, r, d, false) }))
	mux.HandleFunc("POST /sites/{id}/clients/{uid}/enable", gererComptes(func(w http.ResponseWriter, r *http.Request, d *app.Deps) { etatClient(w, r, d, true) }))
	mux.HandleFunc("POST /sites/{id}/clients/{uid}/invite", gererComptes(reinviterClient))
	mux.HandleFunc("POST /sites/{id}/clients/{uid}/reset-2fa", auth.Droit(auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) {
		reinitialiserClient(w, r, d)
	}), droits.UtilisateursGerer))
}

// siteEtClient reads {id} and {uid}; the site must be visible (404
// otherwise, written by tete) and the client granted it.
func siteEtClient(w http.ResponseWriter, r *http.Request, d *app.Deps) (siteID, uid int64, ok bool) {
	t, ok := tete(w, r, d, "access")
	if !ok {
		return 0, 0, false
	}
	uid, err := strconv.ParseInt(r.PathValue("uid"), 10, 64)
	if err == nil {
		err = utilisateurs.CheckSiteClient(r.Context(), d, t.ID, uid)
	}
	switch {
	case err == nil:
		return t.ID, uid, true
	case errors.Is(err, utilisateurs.ErrClientNotFound) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, strconv.ErrRange):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "users.error.not_found"))
	default:
		erreurInterne(w, r, err)
	}
	return 0, 0, false
}

// echecClient renders an input error in the tab, or a 500.
func echecClient(w http.ResponseWriter, r *http.Request, d *app.Deps, err error, v vueAcces) {
	if errors.Is(err, utilisateurs.ErrClientNotFound) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "users.error.not_found"))
		return
	}
	message, code, ok := utilisateurs.ClientMessage(r.Context(), err)
	if !ok {
		erreurInterne(w, r, err)
		return
	}
	v.Ko = true
	afficherAcces(w, r, d, code, message, v)
}

// inviterClient serves POST /sites/{id}/clients: the e-mail alone.
func inviterClient(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	t, ok := tete(w, r, d, "access")
	if !ok {
		return
	}
	ctx := r.Context()
	email, langue := r.PostFormValue("email"), r.PostFormValue("langue")
	x, err := utilisateurs.InviteClient(r, d, t.ID, email, langue, app.UtilisateurDe(ctx))
	if err != nil {
		echecClient(w, r, d, err, vueAcces{Email: email, Langue: langue})
		return
	}
	message := i18n.TC(ctx, "clients.granted", x.Email)
	if x.Invite && x.Lien == "" {
		message = i18n.TC(ctx, "users.invite.sent", x.Email)
	}
	afficherAcces(w, r, d, http.StatusOK, message, vueAcces{Invite: &x})
}

// retirerClient serves POST /sites/{id}/clients/{uid}/revoke: the site
// only, the account keeps its other sites.
func retirerClient(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	site, uid, ok := siteEtClient(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	var email string
	for _, c := range clientsOuRien(r, d, site) {
		if c.ID == uid {
			email = c.Email
		}
	}
	if err := utilisateurs.RevokeClientSite(ctx, d, app.UtilisateurDe(ctx), site, uid); err != nil {
		echecClient(w, r, d, err, vueAcces{})
		return
	}
	afficherAcces(w, r, d, http.StatusOK, i18n.TC(ctx, "clients.revoked", email), vueAcces{})
}

// clientsOuRien returns the site's clients, nil on error (for a message).
func clientsOuRien(r *http.Request, d *app.Deps, site int64) []utilisateurs.Client {
	l, _ := utilisateurs.SiteClients(r.Context(), d, site)
	return l
}

// etatClient serves POST /sites/{id}/clients/{uid}/disable and /enable.
func etatClient(w http.ResponseWriter, r *http.Request, d *app.Deps, actif bool) {
	site, uid, ok := siteEtClient(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := utilisateurs.SetClientActive(ctx, d, app.UtilisateurDe(ctx), site, uid, actif); err != nil {
		echecClient(w, r, d, err, vueAcces{})
		return
	}
	message := i18n.TC(ctx, "users.enabled")
	if !actif {
		message = i18n.TC(ctx, "users.disabled")
	}
	afficherAcces(w, r, d, http.StatusOK, message, vueAcces{})
}

// reinviterClient serves POST /sites/{id}/clients/{uid}/invite: a new
// invitation, the previous one cancelled.
func reinviterClient(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	site, uid, ok := siteEtClient(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	x, err := utilisateurs.ReinviteClient(r, d, app.UtilisateurDe(ctx), site, uid)
	if err != nil {
		echecClient(w, r, d, err, vueAcces{})
		return
	}
	message := ""
	if x.Lien == "" {
		message = i18n.TC(ctx, "users.invite.sent", x.Email)
	}
	afficherAcces(w, r, d, http.StatusOK, message, vueAcces{Invite: &x})
}

// reinitialiserClient serves POST /sites/{id}/clients/{uid}/reset-2fa
// (elevation, confirm=1), as the Users screen does.
func reinitialiserClient(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if r.PostFormValue("confirm") != "1" {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "users.2fa.reset.unconfirmed"))
		return
	}
	_, uid, ok := siteEtClient(w, r, d)
	if !ok {
		return
	}
	if err := auth.ReinitialiserDeuxFAParID(ctx, d, uid, app.UtilisateurDe(ctx)); err != nil {
		erreurInterne(w, r, err)
		return
	}
	afficherAcces(w, r, d, http.StatusOK, i18n.TC(ctx, "users.2fa.reset.done"), vueAcces{})
}
