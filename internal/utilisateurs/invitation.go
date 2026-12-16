package utilisateurs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// An invitation is a single-use link, valid 72 h, of which only the
// token's hash is stored. The token is written neither to the journal nor
// to a log: it only lives in the mail, or in the page that displays it
// once to the admin when no SMTP is configured.
const (
	dureeInvitation  = 72 * time.Hour
	tailleInvitation = 32
)

// ErrDejaAcceptee: the account already has its password.
var ErrDejaAcceptee = errors.New("invitation déjà acceptée")

// Inviter cancels the pending invitations of account utilisateurID and
// creates a new one; it returns its token in clear. parID is the inviting
// admin. ErrDejaAcceptee if the account already has a password.
func Inviter(ctx context.Context, d *app.Deps, utilisateurID, parID int64) (string, error) {
	b := make([]byte, tailleInvitation)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var hash string
	err = tx.QueryRowContext(ctx, `SELECT mdp_hash FROM utilisateurs WHERE id = ?`, utilisateurID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errIntrouvableUtilisateur
	}
	if err != nil {
		return "", err
	}
	if hash != mdpInvitation {
		return "", ErrDejaAcceptee
	}
	maintenant := time.Now()
	if err := annulerInvitations(ctx, tx, utilisateurID, maintenant.Unix()); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO invitations (jeton_hash, utilisateur_id, cree_par, cree_le, expire_le) VALUES (?, ?, ?, ?, ?)`,
		store.HashJeton(jeton), utilisateurID, parID, maintenant.Unix(), maintenant.Add(dureeInvitation).Unix()); err != nil {
		return "", err
	}
	return jeton, tx.Commit()
}

// annulerInvitations cancels the account's pending invitations.
func annulerInvitations(ctx context.Context, tx *sql.Tx, utilisateurID, maintenant int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE invitations SET annulee_le = ? WHERE utilisateur_id = ? AND utilise_le IS NULL AND annulee_le IS NULL`,
		maintenant, utilisateurID)
	return err
}

// lienInvitation returns the token's absolute URL: on RELAIS_PUBLIC_URL,
// or failing that on the request's host. The latter is only ever shown to
// the admin who invites, on the host they use, never mailed: the Host
// header is chosen by whoever sends the request.
func lienInvitation(r *http.Request, d *app.Deps, jeton string) string {
	base := strings.TrimSuffix(d.Cfg.URLPublique, "/")
	if base == "" {
		schema := "http"
		if r.TLS != nil || d.Cfg.CookieSecure {
			schema = "https"
		}
		base = schema + "://" + r.Host
	}
	return base + "/invite/" + jeton
}

// inviterCompte invites account id on behalf of admin u: by mail if SMTP
// and RELAIS_PUBLIC_URL are configured, otherwise the link is returned to
// be displayed once.
func inviterCompte(r *http.Request, d *app.Deps, id int64, u *app.Utilisateur) (*cree, error) {
	return inviterPour(r, d, id, u, "")
}

// inviterPour is inviterCompte; site, for a client account, the site whose
// documentation u gives it ("" for a technician). With link_only in the
// form, no mail: the link is shown, for u to write the message.
func inviterPour(r *http.Request, d *app.Deps, id int64, u *app.Utilisateur, site string) (*cree, error) {
	ctx := r.Context()
	jeton, err := Inviter(ctx, d, id, u.ID)
	if err != nil {
		return nil, err
	}
	var nom, email string
	if err := d.DB.QueryRowContext(ctx, `SELECT nom, email FROM utilisateurs WHERE id = ?`, id).Scan(&nom, &email); err != nil {
		return nil, err
	}
	c := &cree{Nom: nom}
	lien := lienInvitation(r, d, jeton)
	var envoyee bool
	seulLien := r.PostFormValue("link_only") == "1"
	switch {
	case d.Cfg.URLPublique == "", seulLien:
	case site != "":
		envoyee, err = notifications.SendClientInvitation(ctx, d, id, lien, u.Nom, site)
	default:
		envoyee, err = notifications.EnvoyerInvitation(ctx, d, id, lien)
	}
	if err != nil {
		log.Printf("utilisateurs: mise en file de l'invitation du compte %d : %v", id, err)
	}
	if !envoyee {
		c.Lien = lien
	}
	action := "journal.invitation_sent"
	if seulLien {
		action = "journal.invitation_link"
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, nom+" · "+email); err != nil {
		return nil, err
	}
	return c, nil
}

// messageInvitation returns the banner that follows an invitation sent by
// mail.
func messageInvitation(ctx context.Context, c *cree) string {
	if c.Lien != "" {
		return ""
	}
	return i18n.TC(ctx, "users.invite.sent", c.Nom)
}

// renvoyer serves POST /users/{id}/invite: new invitation, the old one is
// cancelled.
func renvoyer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id := idChemin(r)
	c, err := inviterCompte(r, d, id, app.UtilisateurDe(ctx))
	switch {
	case errors.Is(err, errIntrouvableUtilisateur):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "users.error.not_found"))
	case errors.Is(err, ErrDejaAcceptee):
		ficheEnregistree(w, r, d, http.StatusConflict, id, messageErreur(ctx, err), true, nil)
	case err != nil:
		erreurInterne(w, r, err)
	default:
		ficheEnregistree(w, r, d, http.StatusOK, id, messageInvitation(ctx, c), false, c)
	}
}

// reinitialiserDeuxFA serves POST /users/{id}/reset-2fa (admin,
// elevation, confirm=1).
func reinitialiserDeuxFA(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if r.PostFormValue("confirm") != "1" {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "users.2fa.reset.unconfirmed"))
		return
	}
	id := idChemin(r)
	err := auth.ReinitialiserDeuxFAParID(ctx, d, id, app.UtilisateurDe(ctx))
	switch {
	case errors.Is(err, auth.ErrUtilisateurInconnu):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "users.error.not_found"))
	case err != nil:
		erreurInterne(w, r, err)
	default:
		ficheEnregistree(w, r, d, http.StatusOK, id, i18n.TC(ctx, "users.2fa.reset.done"), false, nil)
	}
}

// invite is the account of a valid invitation.
type invite struct {
	ID                 int64
	Nom, Email, Langue string
	Jeton              string
	Message            string
	Ko                 bool
	// Client: a client account, invited by its address alone, which
	// chooses its name here; Saisi, the name typed.
	Client bool
	Saisi  string
	// ParID and ParNom: the account that invited, the author of the
	// account's creation; nil for the system.
	ParID  *int64
	ParNom string
}

// lireInvitation returns the account of the token's valid invitation; ok
// false if the token is unknown, used, cancelled, expired or the account
// disabled.
func lireInvitation(ctx context.Context, d *app.Deps, jeton string) (v invite, ok bool, err error) {
	var parNom sql.NullString
	err = d.DB.QueryRowContext(ctx, `SELECT u.id, u.nom, u.email, u.langue, u.client, p.id, p.nom FROM invitations i JOIN utilisateurs u ON u.id = i.utilisateur_id
		LEFT JOIN utilisateurs p ON p.id = i.cree_par
		WHERE i.jeton_hash = ? AND i.utilise_le IS NULL AND i.annulee_le IS NULL AND i.expire_le > ? AND u.actif = 1`,
		store.HashJeton(jeton), time.Now().Unix()).Scan(&v.ID, &v.Nom, &v.Email, &v.Langue, &v.Client, &v.ParID, &parNom)
	v.ParNom = parNom.String
	if errors.Is(err, sql.ErrNoRows) {
		return invite{}, false, nil
	}
	v.Jeton = jeton
	return v, err == nil, err
}

// erreurInvitation logs without the path, which carries the token.
func erreurInvitation(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("utilisateurs: invitation : %v", err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}

// servirInvitation serves GET and POST /invite/{jeton} (public): the
// invitee chooses their password, then must enrol a second factor.
func servirInvitation(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	w.Header().Set("Cache-Control", "no-store")
	// The token is in the path: it does not leave the hub. same-origin and
	// not no-referrer, which would make the form send Origin: null (refused)
	// on a hub served over http.
	w.Header().Set("Referrer-Policy", "same-origin")
	v, ok, err := lireInvitation(r.Context(), d, r.PathValue("jeton"))
	if err != nil {
		erreurInvitation(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "invite.error.invalid"))
		return
	}
	r = r.WithContext(i18n.AvecLangue(r.Context(), v.Langue))
	if r.Method != http.MethodPost {
		afficherInvitation(w, r, http.StatusOK, v)
		return
	}
	accepterInvitation(w, r, d, v)
}

func afficherInvitation(w http.ResponseWriter, r *http.Request, code int, v invite) {
	ui.Afficher(w, r, gabarits, "invitation", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "invite.title"), Nu: true, Donnees: v, Message: v.Message})
}

func accepterInvitation(w http.ResponseWriter, r *http.Request, d *app.Deps, v invite) {
	ctx := r.Context()
	mdp := r.PostFormValue("mot_de_passe")
	// A client gives its name; nothing else of the form is read, its role
	// and its sites stay those of the invitation.
	v.Saisi = strings.TrimSpace(r.PostFormValue("nom"))
	errMdp := auth.CheckNewPassword(mdp)
	switch {
	case v.Client && (v.Saisi == "" || len([]rune(v.Saisi)) > 100):
		v.Message, v.Ko = i18n.TC(ctx, "users.error.name_required"), true
	case errMdp != nil:
		v.Message, v.Ko = messageErreur(ctx, errMdp), true
	case mdp != r.PostFormValue("confirmation"):
		v.Message, v.Ko = i18n.TC(ctx, "profile.password.mismatch"), true
	}
	if v.Ko {
		afficherInvitation(w, r, http.StatusBadRequest, v)
		return
	}
	hash, err := auth.HacherMotDePasse(mdp)
	if err != nil {
		erreurInvitation(w, r, err)
		return
	}
	servie, err := func() (bool, error) {
		tx, err := d.DB.BeginTx(ctx, nil)
		if err != nil {
			return false, err
		}
		defer tx.Rollback()
		maintenant := time.Now().Unix()
		// The condition replays that of lireInvitation: two simultaneous
		// submissions of the same link only serve one.
		res, err := tx.ExecContext(ctx, `UPDATE invitations SET utilise_le = ?1
			WHERE jeton_hash = ?2 AND utilisateur_id = ?3 AND utilise_le IS NULL AND annulee_le IS NULL AND expire_le > ?1`,
			maintenant, store.HashJeton(v.Jeton), v.ID)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET mdp_hash = ? WHERE id = ? AND actif = 1`, hash, v.ID); err != nil {
			return false, err
		}
		if v.Client {
			if _, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET nom = ? WHERE id = ? AND client = 1`, v.Saisi, v.ID); err != nil {
				return false, err
			}
			v.Nom = v.Saisi
		}
		return true, tx.Commit()
	}()
	if err != nil {
		erreurInvitation(w, r, err)
		return
	}
	if !servie {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "invite.error.invalid"))
		return
	}
	if err := journal.Ecrire(ctx, d.DB, &v.ID, v.Nom, nil, "journal.invitation_accepted", v.Email); err != nil {
		log.Printf("utilisateurs: journal : %v", err)
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurCree, Quand: time.Now(), SujetID: &v.ID, ActeurID: v.ParID,
		Acteur: v.ParNom, Detail: map[string]string{"nom": v.Nom, "email": v.Email}})
	if err := auth.OuvrirSessionInscription(w, r, d, v.ID); err != nil {
		erreurInvitation(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/security", http.StatusSeeOther)
}
