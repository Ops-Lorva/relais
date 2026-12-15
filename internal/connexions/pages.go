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

// Register mounts the actions on a box's connections. Declaring or
// removing an address changes the vault's targets: elevated session.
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
	mux.HandleFunc("POST /devices/{id}/connections/telnet", auth.ExigerElevation(d, avec(addTelnet)))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/name", avec(renommer))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/name/reset", avec(revenir))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/retire", auth.ExigerElevation(d, avec(retirer)))
	mux.HandleFunc("POST /devices/{id}/connections/{c}/access", auth.ExigerElevation(d, avec(setAccess)))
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

// AfficherFiche redisplays the sheet of box id with message (error) and
// the refused input of the add form (address, port), like the other
// forms; set by the boitiers package. nil: the error page alone.
var AfficherFiche func(w http.ResponseWriter, r *http.Request, id int64, code int, message string, saisie map[string]string)

func ajouterSSH(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	addDeclared(w, r, d, id, "ssh")
}

func addTelnet(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	addDeclared(w, r, d, id, "telnet")
}

// readAccess reads the platform and credential_id fields of a form (empty:
// none); an unreadable credential is refused.
func readAccess(r *http.Request) (string, int64, error) {
	platform := strings.TrimSpace(r.PostFormValue("platform"))
	var credential int64
	if v := strings.TrimSpace(r.PostFormValue("credential_id")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return "", 0, ErrCredential
		}
		credential = n
	}
	return platform, credential, nil
}

// setAccess sets the platform and credential of a declared connection.
func setAccess(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	// Rights check first: a refused input does not reveal the box.
	if err := adressesPour(ctx, d, u, id, droits.AdressesGerer, droits.SSHDeclare); err != nil {
		repondre(w, r, id, err)
		return
	}
	platform, credential, err := readAccess(r)
	if err == nil {
		err = SetCommandAccess(ctx, d, u, id, r.PathValue("c"), platform, credential)
	}
	repondre(w, r, id, err)
}

// addDeclared handles the add form of an address of type kind (ssh,
// telnet), with its platform and credential if given, checked before
// anything is declared; a refused address is redisplayed with its type.
func addDeclared(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, kind string) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	// Rights check first: a refused input does not reveal the box.
	if err := adressesPour(ctx, d, u, id, droits.AdressesGerer, droits.SSHDeclare); err != nil {
		repondre(w, r, id, err)
		return
	}
	platform, credential, err := readAccess(r)
	if err == nil {
		err = checkAccess(ctx, d, id, platform, credential)
	}
	if err != nil {
		repondre(w, r, id, err)
		return
	}
	saisie := map[string]string{"adresse": r.PostFormValue("adresse"), "port": r.PostFormValue("port")}
	add, port := AjouterSSH, 22
	if kind == "telnet" {
		saisie["type"] = "telnet"
		add, port = AddTelnet, TelnetPort
	}
	a, err := netip.ParseAddr(strings.TrimSpace(saisie["adresse"]))
	if p := strings.TrimSpace(saisie["port"]); p != "" && err == nil {
		port, err = strconv.Atoi(p)
	}
	if err != nil {
		err = ErrAdresse
	} else if _, err = add(ctx, d, u, id, a, port); err == nil && (platform != "" || credential != 0) {
		err = SetCommandAccess(ctx, d, u, id, kind+":"+a.String(), platform, credential)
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

// accepterCle accepts the host key seen on an SSH address, the one whose
// fingerprint the admin read (empreinte field).
func accepterCle(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	repondre(w, r, id, AccepterCleHote(ctx, d, app.UtilisateurDe(ctx), id, r.PathValue("c"), r.PostFormValue("empreinte")))
}

func retirer(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	ctx := r.Context()
	repondre(w, r, id, Retirer(ctx, d, app.UtilisateurDe(ctx), id, r.PathValue("c")))
}

// repondre sends back to the box, or to its Terminal tab on the same
// connection (retour=terminal), or returns the error.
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
	case errors.Is(err, ErrPlatform):
		ui.Erreur(w, r, http.StatusUnprocessableEntity, i18n.TC(ctx, "connexions.error.platform"))
	case errors.Is(err, ErrCredential):
		ui.Erreur(w, r, http.StatusUnprocessableEntity, i18n.TC(ctx, "connexions.error.credential"))
	case errors.Is(err, ErrCleAutre):
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "connexions.error.host_key_changed_again"))
	default:
		log.Printf("connexions: %s %s : %v", r.Method, r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "connexions.error.internal"))
	}
}
