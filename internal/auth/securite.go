package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// dureeTOTPEnAttente : un TOTP non confirmé dans ce délai ne se confirme
// plus.
const dureeTOTPEnAttente = 15 * time.Minute

// pageSecurite est la donnée de securite.html.
type pageSecurite struct {
	deuxfa.Facteurs
	Inscription bool // session sans facteur : inscription forcée
	Passkeys    bool // passkeys actives
	Ko          bool
	EnAttente   *totpEnAttente
}

// totpEnAttente est un TOTP à confirmer, affiché une fois.
type totpEnAttente struct {
	ID     int64
	Secret string
	QR     template.URL
}

func (c *controle) monterSecurite(mux *http.ServeMux) {
	mux.HandleFunc("GET /account/security", func(w http.ResponseWriter, r *http.Request) { c.afficherSecurite(w, r, "", 0, nil) })
	mux.HandleFunc("GET /profile/security", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/account/security", http.StatusMovedPermanently)
	})
	afficherSecurite = func(w http.ResponseWriter, r *http.Request, message string, code int) {
		c.afficherSecuriteKo(w, r, message, code, nil, code >= 400)
	}
	mux.HandleFunc("POST /profile/security/totp", c.siFacteur(c.commencerTOTP))
	mux.HandleFunc("POST /profile/security/totp/{id}/confirm", c.lim.limiter(c.confirmerTOTP))
	mux.HandleFunc("POST /profile/security/totp/{id}/remove", ExigerElevation(c.d, c.retirer(deuxfa.RetirerTOTP, "journal.2fa_totp_removed")))
	mux.HandleFunc("POST /profile/security/passkeys/options", c.siFacteur(c.optionsInscriptionPasskey))
	mux.HandleFunc("POST /profile/security/passkeys", c.inscrirePasskey)
	mux.HandleFunc("POST /profile/security/passkeys/{id}/remove", ExigerElevation(c.d, c.retirer(deuxfa.RetirerPasskey, "journal.2fa_passkey_removed")))
	mux.HandleFunc("POST /profile/security/recovery-codes", c.siFacteur(c.regenererCodes))
}

// siFacteur exige l'élévation d'une session complète ; une session en
// inscription forcée (aucun facteur encore) passe.
func (c *controle) siFacteur(h http.HandlerFunc) http.HandlerFunc {
	eleve := ExigerElevation(c.d, h)
	return func(w http.ResponseWriter, r *http.Request) {
		if sessionDe(r.Context()).etat == etatInscription {
			h(w, r)
			return
		}
		eleve(w, r)
	}
}

// afficherSecurite est posée par monterSecurite : voir AfficherSecurite.
var afficherSecurite func(w http.ResponseWriter, r *http.Request, message string, code int)

// AfficherSecurite affiche Mon compte › Sécurité avec un message (code ≥
// 400 : erreur) ; le changement de mot de passe (paquet utilisateurs)
// s'y affiche.
func AfficherSecurite(w http.ResponseWriter, r *http.Request, message string, code int) {
	if afficherSecurite == nil {
		// Sans les routes de ce paquet (tests d'un autre paquet) : le
		// message seul.
		ui.Erreur(w, r, code, message)
		return
	}
	afficherSecurite(w, r, message, code)
}

func (c *controle) afficherSecurite(w http.ResponseWriter, r *http.Request, message string, code int, attente *totpEnAttente) {
	c.afficherSecuriteKo(w, r, message, code, attente, code >= 400 || (message != "" && attente == nil))
}

func (c *controle) afficherSecuriteKo(w http.ResponseWriter, r *http.Request, message string, code int, attente *totpEnAttente, ko bool) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	f, err := deuxfa.Lister(ctx, c.d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	inscription := sessionDe(ctx).etat == etatInscription
	ui.Afficher(w, r, gabarits, "securite", ui.Page{Titre: i18n.TC(ctx, "security.title"), Nav: "compte.securite", Nu: inscription,
		Message: message, Code: code,
		Donnees: pageSecurite{Facteurs: f, Inscription: inscription, Passkeys: c.wa != nil, Ko: ko, EnAttente: attente}})
}

// changement note au journal un changement de facteur de u et publie
// compte.securite.
func (c *controle) changement(r *http.Request, u *app.Utilisateur, action string) {
	if err := journal.Ecrire(r.Context(), c.d.DB, &u.ID, u.Nom, nil, action, ""); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	c.d.Evenements.Publier(evenements.Evenement{Type: evenements.CompteSecurite, Quand: time.Now(), SujetID: &u.ID, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: map[string]string{"action": strings.TrimPrefix(action, "journal.2fa_")}})
}

// commencerTOTP sert POST /profile/security/totp : le TOTP en attente
// précédent est retiré, le nouveau est affiché pour confirmation.
func (c *controle) commencerTOTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	if _, err := c.d.DB.ExecContext(ctx, `UPDATE totp SET retire_le = ?
		WHERE utilisateur_id = ? AND confirme_le IS NULL AND retire_le IS NULL`, time.Now().Unix(), u.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	nom := strings.TrimSpace(r.PostFormValue("nom"))
	if nom == "" {
		nom = "TOTP"
	}
	id, secret, _, qr, err := deuxfa.CommencerTOTP(ctx, c.d, u, nom)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	c.afficherSecurite(w, r, "", 0, attenteTOTP(id, secret, qr))
}

// attenteTOTP présente le TOTP id à confirmer.
func attenteTOTP(id int64, secret string, qr []byte) *totpEnAttente {
	return &totpEnAttente{ID: id, Secret: secret, QR: template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(qr))}
}

// confirmerTOTP sert POST /profile/security/totp/{id}/confirm.
func (c *controle) confirmerTOTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	maintenant := time.Now()
	if _, err := c.d.DB.ExecContext(ctx, `UPDATE totp SET retire_le = ?
		WHERE id = ? AND utilisateur_id = ? AND confirme_le IS NULL AND retire_le IS NULL AND cree_le < ?`,
		maintenant.Unix(), id, u.ID, maintenant.Add(-dureeTOTPEnAttente).Unix()); err != nil {
		erreurInterne(w, r, err)
		return
	}
	err = deuxfa.ConfirmerTOTP(ctx, c.d, u.ID, id, strings.TrimSpace(r.PostFormValue("code")))
	if errors.Is(err, deuxfa.ErrCodeRefuse) || errors.Is(err, deuxfa.ErrFacteurInconnu) {
		// Code refusé : l'inscription reste en cours, même secret ; les
		// essais sont bornés par le limiteur de la route.
		var attente *totpEnAttente
		secret, _, qr, err := deuxfa.ReprendreTOTP(ctx, c.d, u, id)
		switch {
		case err == nil:
			attente = attenteTOTP(id, secret, qr)
		case !errors.Is(err, deuxfa.ErrFacteurInconnu):
			erreurInterne(w, r, err)
			return
		}
		c.afficherSecuriteKo(w, r, i18n.TC(ctx, "verify.error.refused"), 0, attente, true)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	c.changement(r, u, "journal.2fa_totp_added")
	c.facteurInscrit(w, r, "totp")
}

// facteurInscrit termine l'ajout d'un facteur : en inscription forcée, les
// autres sessions incomplètes du compte sont fermées et, pour un TOTP, les
// codes de secours sont tirés et affichés (la session devient complète) ;
// sinon retour à /profile/security.
func (c *controle) facteurInscrit(w http.ResponseWriter, r *http.Request, facteur string) {
	ctx := r.Context()
	s := sessionDe(ctx)
	if s.etat != etatInscription {
		http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		return
	}
	if err := fermerAutresIncompletes(r, c.d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	c.afficherCodes(w, r, facteur)
}

// fermerAutresIncompletes fait expirer les autres sessions incomplètes du
// compte : ouvertes par le seul mot de passe quand le compte n'avait aucun
// facteur, elles ne doivent pas profiter de celui qu'on vient d'inscrire.
func fermerAutresIncompletes(r *http.Request, d *app.Deps) error {
	ctx := r.Context()
	maintenant := time.Now().Unix()
	_, err := d.DB.ExecContext(ctx, `UPDATE sessions_web SET expire_le = ?
		WHERE utilisateur_id = ? AND jeton_hash != ? AND etat != 'ok' AND expire_le > ?`,
		maintenant, app.UtilisateurDe(ctx).ID, sessionDe(ctx).hash, maintenant)
	return err
}

// afficherCodes tire de nouveaux codes de secours, rend la session
// complète (facteur donné, "" pour garder l'actuel) et affiche les codes,
// une seule fois.
func (c *controle) afficherCodes(w http.ResponseWriter, r *http.Request, facteur string) {
	ctx := r.Context()
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	codes, err := deuxfa.NouveauxCodesSecours(ctx, c.d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if facteur == "" {
		facteur = s.facteur
	}
	if err := changerEtat(w, r, c.d, etatOK, facteur); err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Pendant l'installation, « Continuer » mène à l'étape suivante.
	suite, err := cibleInstallation(ctx, c.d, u, "/devices")
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if suite == "" {
		suite = "/devices"
	}
	w.Header().Set("Cache-Control", "no-store")
	ui.Afficher(w, r, gabarits, "codes", ui.Page{Titre: i18n.TC(ctx, "security.codes.title"), Nu: true, Donnees: vueCodes{Codes: codes, Suite: suite}})
}

// vueCodes est la donnée de codes.html.
type vueCodes struct {
	Codes []string
	Suite string // page où mène « Continuer »
}

// regenererCodes sert POST /profile/security/recovery-codes : élévation
// exigée, sauf pour la session qui vient d'inscrire le premier facteur.
func (c *controle) regenererCodes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	ok, err := deuxfa.AuMoinsUn(ctx, c.d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		return
	}
	c.changement(r, u, "journal.2fa_codes_renewed")
	c.afficherCodes(w, r, "")
}

// retirer sert le retrait d'un facteur par f ; le dernier facteur ne se
// retire pas (409).
func (c *controle) retirer(f func(ctx context.Context, d *app.Deps, utilisateurID, id int64) error, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		u := app.UtilisateurDe(ctx)
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch err := f(ctx, c.d, u.ID, id); {
		case errors.Is(err, deuxfa.ErrDernierFacteur):
			c.afficherSecurite(w, r, i18n.TC(ctx, "security.error.last_factor"), http.StatusConflict, nil)
		case errors.Is(err, deuxfa.ErrFacteurInconnu):
			http.NotFound(w, r)
		case err != nil:
			erreurInterne(w, r, err)
		default:
			c.changement(r, u, action)
			http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		}
	}
}

// optionsInscriptionPasskey sert POST /profile/security/passkeys/options :
// défi lié à la session.
func (c *controle) optionsInscriptionPasskey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if c.wa == nil {
		http.NotFound(w, r)
		return
	}
	options, defi, err := c.wa.CommencerInscription(ctx, c.d, app.UtilisateurDe(ctx), sessionDe(ctx).hash)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	envoyerOptions(w, options, defi)
}

// inscrirePasskey sert POST /profile/security/passkeys. Le défi, lié à la
// session, a été obtenu avec l'élévation s'il le fallait. En inscription
// forcée, la réponse {"codes": true} demande au navigateur de poster
// /profile/security/recovery-codes pour afficher les codes de secours.
func (c *controle) inscrirePasskey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if c.wa == nil {
		http.NotFound(w, r)
		return
	}
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	p, err := lireReponsePasskey(r)
	if err != nil {
		repondreJSON(w, http.StatusBadRequest, map[string]string{"erreur": "requete"})
		return
	}
	nom := strings.TrimSpace(p.Nom)
	if len(nom) > 100 {
		nom = nom[:100]
	}
	err = c.wa.TerminerInscription(ctx, c.d, u, s.hash, p.Defi, nom, p.Reponse)
	if errors.Is(err, deuxfa.ErrPasskeyRefusee) || errors.Is(err, deuxfa.ErrDefiInconnu) {
		repondreJSON(w, http.StatusForbidden, map[string]string{"erreur": "refusee"})
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	c.changement(r, u, "journal.2fa_passkey_added")
	if s.etat != etatInscription {
		repondreJSON(w, http.StatusOK, map[string]string{"redirection": "/account/security"})
		return
	}
	if err := fermerAutresIncompletes(r, c.d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	repondreJSON(w, http.StatusOK, map[string]bool{"codes": true})
}
