package utilisateurs

import (
	"errors"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/techniciens"
)

// tirerPIN draws a new technician PIN for the logged-in user and displays
// it, only once, in a response that is not cached.
func tirerPIN(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) {
		p, err := techniciens.TirerPIN(r.Context(), d, app.UtilisateurDe(r.Context()))
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		afficherProfil(w, r, d, http.StatusOK, i18n.TC(r.Context(), "profile.pin.drawn"), false, tires{PIN: p})
	})(w, r)
}

// choisirPIN records the PIN chosen by the logged-in user, without ever
// redisplaying it or saying whether it is already someone else's.
func choisirPIN(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		w.Header().Set("Cache-Control", "no-store")
		p := r.PostFormValue("pin")
		if p != r.PostFormValue("confirmation") {
			pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.pin.mismatch"), true)
			return
		}
		err := techniciens.ChoisirPIN(ctx, d, app.UtilisateurDe(ctx), p)
		switch {
		case errors.Is(err, techniciens.ErrPINFormat):
			pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.pin.format"), true)
		case errors.Is(err, techniciens.ErrPINTrivial):
			pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.pin.trivial"), true)
		case err != nil:
			erreurInterne(w, r, err)
		default:
			pageProfil(w, r, d, http.StatusOK, i18n.TC(ctx, "profile.pin.saved"), false)
		}
	})(w, r)
}

// changerIdentifiant changes the logged-in user's short identifier. The
// identifier is not a secret: saying it is taken reveals nothing.
func changerIdentifiant(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	err := techniciens.ChangerIdentifiant(ctx, d, u, r.PostFormValue("identifiant"))
	switch {
	case errors.Is(err, techniciens.ErrIdentifiantFormat):
		pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.identifier.invalid"), true)
		return
	case errors.Is(err, techniciens.ErrIdentifiantPris):
		pageProfil(w, r, d, http.StatusConflict, i18n.TC(ctx, "profile.identifier.taken"), true)
		return
	}
	var id string
	if err == nil {
		id, err = techniciens.Identifiant(ctx, d, u.ID)
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.identifier_changed", id)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	pageProfil(w, r, d, http.StatusOK, i18n.TC(ctx, "profile.identifier.changed"), false)
}
