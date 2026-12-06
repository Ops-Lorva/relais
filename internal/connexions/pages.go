package connexions

import (
	"errors"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Register monte les actions sur les connexions d'un boîtier. Déclarer ou
// retirer une adresse change les cibles du coffre : session élevée.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps, int64)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil {
				ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "connexions.error.not_found"))
				return
			}
			h(w, r, d, id)
		}
	}
	mux.HandleFunc("POST /devices/{id}/connections/ssh", auth.ExigerElevation(d, avec(ajouterSSH)))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/name", avec(renommer))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/name/reset", avec(revenir))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/retire", auth.ExigerElevation(d, avec(retirer)))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/hostkey", auth.ExigerElevation(d, avec(accepterCle)))
}

func renommer(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	repondre(w, r, id, Renommer(ctx, d, app.UtilisateurDe(ctx), id, r.PathValue("c"), r.PostFormValue("nom")))
}

func revenir(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	repondre(w, r, id, RevenirAuNomLu(ctx, d, app.UtilisateurDe(ctx), id, r.PathValue("c")))
}

// AfficherFiche réaffiche la fiche du boîtier id avec message (erreur) et
// la saisie refusée du formulaire d'ajout (adresse, port), comme les
// autres formulaires ; posée par le paquet boitiers. nil : la page
// d'erreur seule.
var AfficherFiche func(w http.ResponseWriter, r *http.Request, id int64, code int, message string, saisie map[string]string)

func ajouterSSH(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	saisie := map[string]string{"adresse": r.PostFormValue("adresse"), "port": r.PostFormValue("port")}
	a, err := netip.ParseAddr(strings.TrimSpace(saisie["adresse"]))
	port := 22
	if p := strings.TrimSpace(saisie["port"]); p != "" && err == nil {
		port, err = strconv.Atoi(p)
	}
	if err != nil {
		// Contrôle des droits d'abord : une saisie illisible ne révèle pas
		// le boîtier.
		if err := adressesPour(ctx, d, app.UtilisateurDe(ctx), id, droits.AdressesGerer, droits.SSHLibre); err != nil {
			repondre(w, r, id, err)
			return
		}
		err = ErrAdresse
	} else {
		_, err = AjouterSSH(ctx, d, app.UtilisateurDe(ctx), id, a, port)
	}
	if AfficherFiche != nil {
		var cle string
		switch {
		case errors.Is(err, ErrAdresse):
			cle = "connexions.error.address"
		case errors.Is(err, ErrDejaDeclaree):
			cle = "connexions.error.known"
		}
		if cle != "" {
			AfficherFiche(w, r, id, http.StatusUnprocessableEntity, i18n.TC(ctx, cle), saisie)
			return
		}
	}
	repondre(w, r, id, err)
}

// accepterCle accepte la clé d'hôte vue sur une adresse SSH, celle dont
// l'admin a lu l'empreinte (champ empreinte).
func accepterCle(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	repondre(w, r, id, AccepterCleHote(ctx, d, app.UtilisateurDe(ctx), id, r.PathValue("c"), r.PostFormValue("empreinte")))
}

func retirer(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	repondre(w, r, id, Retirer(ctx, d, app.UtilisateurDe(ctx), id, r.PathValue("c")))
}

// repondre renvoie vers le boîtier, ou vers son onglet Terminal sur la
// même connexion (retour=terminal), ou rend l'erreur.
func repondre(w http.ResponseWriter, r *http.Request, id int64, err error) {
	ctx := r.Context()
	switch {
	case err == nil:
		cible := "/devices/" + strconv.FormatInt(id, 10)
		if c := r.PathValue("c"); c != "" && r.PostFormValue("retour") == "terminal" {
			cible += "/terminal?" + url.Values{"c": {strings.TrimPrefix(c, "console:")}}.Encode()
		}
		http.Redirect(w, r, cible, http.StatusSeeOther)
	case errors.Is(err, ErrInconnue):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "connexions.error.not_found"))
	case errors.Is(err, ErrInterdit):
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "connexions.error.forbidden"))
	case errors.Is(err, ErrNom):
		ui.Erreur(w, r, http.StatusUnprocessableEntity, i18n.TC(ctx, "connexions.error.name"))
	case errors.Is(err, ErrAdresse):
		ui.Erreur(w, r, http.StatusUnprocessableEntity, i18n.TC(ctx, "connexions.error.address"))
	case errors.Is(err, ErrDejaDeclaree):
		ui.Erreur(w, r, http.StatusUnprocessableEntity, i18n.TC(ctx, "connexions.error.known"))
	case errors.Is(err, ErrCleAutre):
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "connexions.error.host_key_changed_again"))
	default:
		log.Printf("connexions: %s %s : %v", r.Method, r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "connexions.error.internal"))
	}
}
