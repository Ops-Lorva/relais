package auth

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Second-factor failures (TOTP code, recovery code, passkey) allowed per
// account before lockout, and duration of the lockout.
const (
	echecsMax     = 5
	echecsFenetre = 15 * time.Minute
	dureeBlocage  = 15 * time.Minute
	// essaisDeuxFA: second-factor or elevation requests per address and per
	// minute.
	essaisDeuxFA = 20
)

// controle carries what the second-factor steps, elevation and
// /profile/security share.
type controle struct {
	d      *app.Deps
	wa     *deuxfa.WebAuthn // nil: passkeys disabled
	echecs *echecs
	lim    *limiteur
}

func nouveauControle(d *app.Deps) *controle {
	wa, err := deuxfa.NouveauWebAuthn(d.Cfg)
	if err != nil {
		log.Printf("auth: passkeys désactivées : %v", err)
		wa = nil
	}
	return &controle{
		d:      d,
		wa:     wa,
		echecs: &echecs{d: d},
		lim:    &limiteur{essais: map[string][]time.Time{}, fiables: d.Cfg.ProxiesFiables, max: essaisDeuxFA},
	}
}

// webAuthnActif says whether passkeys are configured (non-empty RP ID).
func webAuthnActif(d *app.Deps) bool { return d.Cfg.RPID != "" }

// echec records the failure of u's second-factor attempt of rank rang
// (echecs.reserver); when it locks the account, the journal records it and
// connexion.echecs is published.
func (c *controle) echec(r *http.Request, u *app.Utilisateur, rang int64) {
	if !c.echecs.noter(u.ID, rang, horloge()) {
		return
	}
	adresse := app.AdresseClient(r, c.d.Cfg.ProxiesFiables)
	if err := journal.Ecrire(r.Context(), c.d.DB, &u.ID, u.Nom, nil, "journal.2fa_failures", adresse); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	c.d.Evenements.Publier(evenements.Evenement{Type: evenements.ConnexionEchecs, Quand: time.Now(), SujetID: &u.ID,
		Detail: map[string]string{"adresse": adresse}})
}

func (c *controle) monterDeuxEtapes(mux *http.ServeMux) {
	mux.HandleFunc("GET /login/verify", c.pageVerification)
	mux.HandleFunc("POST /login/verify", c.lim.limiter(c.verifier))
	mux.HandleFunc("POST /login/verify/passkey/options", c.lim.limiter(c.optionsPasskey("connexion")))
	mux.HandleFunc("POST /login/verify/passkey", c.lim.limiter(c.verifierPasskeyConnexion))
	mux.HandleFunc("POST /login/passkey/options", c.lim.limiter(c.optionsConnexionPasskey))
	mux.HandleFunc("POST /login/passkey", c.lim.limiter(c.connecterPasskey))
}

// pageVerification serves GET /login/verify.
func (c *controle) pageVerification(w http.ResponseWriter, r *http.Request) {
	c.afficherVerification(w, r, "")
}

func (c *controle) afficherVerification(w http.ResponseWriter, r *http.Request, message string) {
	ctx := r.Context()
	if sessionDe(ctx).etat != etatDeuxFA {
		http.Redirect(w, r, "/devices", http.StatusSeeOther)
		return
	}
	f, err := deuxfa.Lister(ctx, c.d, app.UtilisateurDe(ctx).ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "verification", ui.Page{Titre: i18n.TC(ctx, "verify.title"), Nu: true, Message: message,
		Donnees: verification{TOTP: len(f.TOTP) > 0, Passkey: len(f.Passkeys) > 0 && c.wa != nil}})
}

// verifier serves POST /login/verify: TOTP code (6 digits) or recovery
// code.
func (c *controle) verifier(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	if s.etat != etatDeuxFA {
		http.Redirect(w, r, "/devices", http.StatusSeeOther)
		return
	}
	rang, ok := c.echecs.reserver(u.ID, horloge())
	if !ok {
		ui.Erreur(w, r, http.StatusTooManyRequests, i18n.TC(ctx, "auth.error.too_many"))
		return
	}
	code := strings.TrimSpace(r.PostFormValue("code"))
	facteur := ""
	if len(code) == 6 && strings.Trim(code, "0123456789") == "" {
		ok, err := deuxfa.VerifierTOTP(ctx, c.d, u.ID, code, horloge())
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if ok {
			facteur = "totp"
		}
	} else if code != "" {
		ok, err := deuxfa.UtiliserCodeSecours(ctx, c.d, u.ID, code)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if ok {
			facteur = "secours"
		}
	}
	if facteur == "" {
		c.echec(r, u, rang)
		c.afficherVerification(w, r, i18n.TC(ctx, "verify.error.refused"))
		return
	}
	// Other attempts may have locked the account during the check.
	if c.echecs.bloque(u.ID, horloge()) {
		ui.Erreur(w, r, http.StatusTooManyRequests, i18n.TC(ctx, "auth.error.too_many"))
		return
	}
	c.echecs.reussite(u.ID)
	if err := changerEtat(w, r, c.d, etatOK, facteur); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

// reponsePasskey is the JSON body that completes a WebAuthn ceremony.
type reponsePasskey struct {
	Defi    string          `json:"defi"`
	Nom     string          `json:"nom"`
	Reponse json.RawMessage `json:"reponse"`
}

func lireReponsePasskey(r *http.Request) (reponsePasskey, error) {
	var p reponsePasskey
	err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10)).Decode(&p)
	if err == nil && (p.Defi == "" || len(p.Reponse) == 0) {
		err = errors.New("réponse incomplète")
	}
	return p, err
}

// envoyerOptions returns {defi, options} to the browser.
func envoyerOptions(w http.ResponseWriter, options []byte, defi string) {
	repondreJSON(w, http.StatusOK, map[string]any{"defi": defi, "options": json.RawMessage(options)})
}

// optionsPasskey prepares a passkey verification of the session's
// account (usage "connexion": second factor; "elevation"), bound to the
// session.
func (c *controle) optionsPasskey(usage string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if c.wa == nil {
			http.NotFound(w, r)
			return
		}
		u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
		if usage == "connexion" && s.etat != etatDeuxFA {
			repondreJSON(w, http.StatusConflict, map[string]string{"redirection": "/devices"})
			return
		}
		if c.echecs.bloque(u.ID, horloge()) {
			repondreJSON(w, http.StatusTooManyRequests, map[string]string{"erreur": "bloque"})
			return
		}
		options, defi, err := c.wa.CommencerConnexion(ctx, c.d, &u.ID, s.hash, usage)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		envoyerOptions(w, options, defi)
	}
}

// verifierPasskey verifies the response of a passkey of the session's
// account, for the given usage; otherwise responds (403, 429) and returns
// false.
func (c *controle) verifierPasskey(w http.ResponseWriter, r *http.Request, usage string) bool {
	ctx := r.Context()
	if c.wa == nil {
		http.NotFound(w, r)
		return false
	}
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	if c.echecs.bloque(u.ID, horloge()) {
		repondreJSON(w, http.StatusTooManyRequests, map[string]string{"erreur": "bloque"})
		return false
	}
	p, err := lireReponsePasskey(r)
	if err != nil {
		repondreJSON(w, http.StatusBadRequest, map[string]string{"erreur": "requete"})
		return false
	}
	rang, ok := c.echecs.reserver(u.ID, horloge())
	if !ok {
		repondreJSON(w, http.StatusTooManyRequests, map[string]string{"erreur": "bloque"})
		return false
	}
	id, err := c.wa.TerminerConnexion(ctx, c.d, s.hash, usage, p.Defi, p.Reponse)
	if err == nil && id != u.ID {
		err = deuxfa.ErrPasskeyRefusee
	}
	if err != nil {
		if !errors.Is(err, deuxfa.ErrPasskeyRefusee) && !errors.Is(err, deuxfa.ErrDefiInconnu) {
			erreurInterne(w, r, err)
			return false
		}
		c.echec(r, u, rang)
		repondreJSON(w, http.StatusForbidden, map[string]string{"erreur": "refusee"})
		return false
	}
	// Other attempts may have locked the account during the check.
	if c.echecs.bloque(u.ID, horloge()) {
		repondreJSON(w, http.StatusTooManyRequests, map[string]string{"erreur": "bloque"})
		return false
	}
	c.echecs.reussite(u.ID)
	return true
}

// verifierPasskeyConnexion serves POST /login/verify/passkey: the passkey
// as second factor.
func (c *controle) verifierPasskeyConnexion(w http.ResponseWriter, r *http.Request) {
	if sessionDe(r.Context()).etat != etatDeuxFA {
		repondreJSON(w, http.StatusConflict, map[string]string{"redirection": "/devices"})
		return
	}
	if !c.verifierPasskey(w, r, "connexion") {
		return
	}
	if err := changerEtat(w, r, c.d, etatOK, "passkey"); err != nil {
		erreurInterne(w, r, err)
		return
	}
	repondreJSON(w, http.StatusOK, map[string]string{"redirection": "/devices"})
}

// optionsConnexionPasskey serves POST /login/passkey/options: login with
// a passkey alone, without a designated account.
func (c *controle) optionsConnexionPasskey(w http.ResponseWriter, r *http.Request) {
	if c.wa == nil {
		http.NotFound(w, r)
		return
	}
	options, defi, err := c.wa.CommencerConnexion(r.Context(), c.d, nil, "", "connexion")
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	envoyerOptions(w, options, defi)
}

// connecterPasskey serves POST /login/passkey: opens a complete session,
// passkey factor.
func (c *controle) connecterPasskey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if c.wa == nil {
		http.NotFound(w, r)
		return
	}
	p, err := lireReponsePasskey(r)
	if err != nil {
		repondreJSON(w, http.StatusBadRequest, map[string]string{"erreur": "requete"})
		return
	}
	id, err := c.wa.TerminerConnexion(ctx, c.d, "", "connexion", p.Defi, p.Reponse)
	if errors.Is(err, deuxfa.ErrPasskeyRefusee) || errors.Is(err, deuxfa.ErrDefiInconnu) {
		repondreJSON(w, http.StatusForbidden, map[string]string{"erreur": "refusee"})
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if c.echecs.bloque(id, horloge()) {
		repondreJSON(w, http.StatusTooManyRequests, map[string]string{"erreur": "bloque"})
		return
	}
	if _, err := ouvrirSessionEtat(w, r, c.d, id, etatOK, "passkey"); err != nil {
		erreurInterne(w, r, err)
		return
	}
	repondreJSON(w, http.StatusOK, map[string]string{"redirection": "/devices"})
}
