package utilisateurs

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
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

// Forgotten password (migration 999_users_password_resets), offered only
// with a mail server: the account's address gets a single-use link,
// valid one hour, of which only the hash is stored. A new request leaves
// the live links alive (a third party asking for the address must not
// kill the link the owner just received); at most resetsPerAccount live
// at once. The link chooses a new password, cancels the account's other
// links, closes its sessions and elevations and opens none: the next
// login still asks for the second factor. The answer to a request is the
// same whatever the address, and comes before any work on the account.
const (
	resetDuration = time.Hour
	// resetsPerAccount requests per hour reach one address, and as many
	// links live at once for one account.
	resetsPerAccount = 3
)

// resetsRunning tracks the requests being processed after their answer.
var resetsRunning sync.WaitGroup

// WaitPasswordResets waits for the reset requests already answered to be
// processed (tests).
func WaitPasswordResets() { resetsRunning.Wait() }

func init() { auth.PasswordResetOffered = resetOffered }

// resetOffered: a mail server and RELAIS_PUBLIC_URL are configured. The
// link is built on the public URL only, never on the request's Host,
// which anyone posting the form chooses (reset poisoning).
func resetOffered(ctx context.Context, d *app.Deps) bool {
	return d.Cfg.URLPublique != "" && notifications.SMTPConfigure(ctx, d)
}

// routesReset mounts /login/forgot and /login/reset/{jeton}.
func routesReset(mux *http.ServeMux, d *app.Deps) {
	parAdresse := auth.NewLimiteur(d, 0, 0)
	parCompte := auth.NewLimiteur(d, resetsPerAccount, time.Hour)
	mux.HandleFunc("GET /login/forgot", whenOffered(d, func(w http.ResponseWriter, r *http.Request) { pageForgot(w, r, http.StatusOK, false) }))
	mux.HandleFunc("POST /login/forgot", whenOffered(d, parAdresse.Limiter(func(w http.ResponseWriter, r *http.Request) {
		demanderReset(w, r, d, parCompte)
	})))
	mux.HandleFunc("GET /login/reset/{jeton}", whenOffered(d, func(w http.ResponseWriter, r *http.Request) { servirReset(w, r, d) }))
	mux.HandleFunc("POST /login/reset/{jeton}", whenOffered(d, func(w http.ResponseWriter, r *http.Request) { servirReset(w, r, d) }))
}

// whenOffered answers 404 while the reset is not offered (resetOffered).
func whenOffered(d *app.Deps, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !resetOffered(r.Context(), d) {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "ui.error.not_found"))
			return
		}
		h(w, r)
	}
}

// vueForgot is the data of forgot.html; Sent, the request was received.
type vueForgot struct{ Sent bool }

func pageForgot(w http.ResponseWriter, r *http.Request, code int, sent bool) {
	ui.Afficher(w, r, gabarits, "forgot", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "reset.title"), Nu: true, Donnees: vueForgot{Sent: sent}})
}

// demanderReset serves POST /login/forgot: always the same page; the
// account's link is drawn and mailed afterwards, out of the answer's time.
func demanderReset(w http.ResponseWriter, r *http.Request, d *app.Deps, parCompte *auth.Limiteur) {
	email := strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))
	if email != "" && len(email) <= 254 && parCompte.Allow(email) {
		base := strings.TrimSuffix(d.Cfg.URLPublique, "/")
		ctx := context.WithoutCancel(r.Context())
		resetsRunning.Add(1)
		go func() {
			defer resetsRunning.Done()
			if err := envoyerReset(ctx, d, email, base); err != nil {
				log.Printf("utilisateurs: réinitialisation du mot de passe : %v", err)
			}
		}()
	}
	pageForgot(w, r, http.StatusOK, true)
}

// envoyerReset draws a link for the active account of email, whose
// invitation was accepted, and mails it; nothing for any other address,
// nor while the account already has resetsPerAccount live links (the
// limiter is in memory, the table survives a restart).
func envoyerReset(ctx context.Context, d *app.Deps, email, base string) error {
	var id int64
	var actif bool
	var hash string
	err := d.DB.QueryRowContext(ctx, `SELECT id, actif, mdp_hash FROM utilisateurs WHERE email = ?`, email).Scan(&id, &actif, &hash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!actif || hash == mdpInvitation)) {
		return nil
	}
	if err != nil {
		return err
	}
	b := make([]byte, tailleInvitation)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant := time.Now()
	var vivants int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM password_resets WHERE user_id = ? AND used_at IS NULL AND cancelled_at IS NULL AND expires_at > ?`,
		id, maintenant.Unix()).Scan(&vivants); err != nil {
		return err
	}
	if vivants >= resetsPerAccount {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO password_resets (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), id, maintenant.Unix(), maintenant.Add(resetDuration).Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = notifications.SendPasswordReset(ctx, d, id, base+"/login/reset/"+jeton)
	return err
}

// resetCompte is the account of a valid reset link.
type resetCompte struct {
	ID                 int64
	Nom, Email, Langue string
	Jeton              string
}

// lireReset returns the account of the token's live link; ok false if the
// token is unknown, used, cancelled, expired, or the account disabled or
// without a password.
func lireReset(ctx context.Context, d *app.Deps, jeton string) (c resetCompte, ok bool, err error) {
	hash := store.HashJeton(jeton)
	var stocke string
	err = d.DB.QueryRowContext(ctx, `SELECT p.token_hash, u.id, u.nom, u.email, u.langue FROM password_resets p JOIN utilisateurs u ON u.id = p.user_id
		WHERE p.token_hash = ? AND p.used_at IS NULL AND p.cancelled_at IS NULL AND p.expires_at > ? AND u.actif = 1 AND u.mdp_hash <> ?`,
		hash, time.Now().Unix(), mdpInvitation).Scan(&stocke, &c.ID, &c.Nom, &c.Email, &c.Langue)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare([]byte(stocke), []byte(hash)) != 1) {
		return resetCompte{}, false, nil
	}
	c.Jeton = jeton
	return c, err == nil, err
}

// vueReset is the data of reset.html.
type vueReset struct{ Jeton, Email string }

// servirReset serves GET and POST /login/reset/{jeton} (public), in the
// account's language.
func servirReset(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	w.Header().Set("Cache-Control", "no-store")
	// As for /invite: the token is in the path.
	w.Header().Set("Referrer-Policy", "same-origin")
	c, ok, err := lireReset(r.Context(), d, r.PathValue("jeton"))
	if err != nil {
		erreurInvitation(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "reset.error.invalid"))
		return
	}
	r = r.WithContext(i18n.AvecLangue(r.Context(), c.Langue))
	if r.Method != http.MethodPost {
		afficherReset(w, r, http.StatusOK, c, "")
		return
	}
	appliquerReset(w, r, d, c)
}

func afficherReset(w http.ResponseWriter, r *http.Request, code int, c resetCompte, message string) {
	ui.Afficher(w, r, gabarits, "reset", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "reset.title"), Nu: true, Message: message,
		Donnees: vueReset{Jeton: c.Jeton, Email: c.Email}})
}

// appliquerReset sets the new password, consumes the link, cancels the
// account's other links and closes its sessions and elevations, in one
// transaction; then journal and
// compte.securite. Back to the login page, without a session.
func appliquerReset(w http.ResponseWriter, r *http.Request, d *app.Deps, c resetCompte) {
	ctx := r.Context()
	mdp := r.PostFormValue("mot_de_passe")
	switch err := auth.CheckNewPassword(mdp); {
	case err != nil:
		afficherReset(w, r, http.StatusBadRequest, c, messageErreur(ctx, err))
		return
	case mdp != r.PostFormValue("confirmation"):
		afficherReset(w, r, http.StatusBadRequest, c, i18n.TC(ctx, "profile.password.mismatch"))
		return
	}
	hash, err := auth.HacherMotDePasse(mdp)
	if err != nil {
		erreurInvitation(w, r, err)
		return
	}
	servi, err := func() (bool, error) {
		tx, err := d.DB.BeginTx(ctx, nil)
		if err != nil {
			return false, err
		}
		defer tx.Rollback()
		maintenant := time.Now().Unix()
		// The condition replays that of lireReset: two submissions of the
		// same link only serve one.
		res, err := tx.ExecContext(ctx, `UPDATE password_resets SET used_at = ?1
			WHERE token_hash = ?2 AND user_id = ?3 AND used_at IS NULL AND cancelled_at IS NULL AND expires_at > ?1`,
			maintenant, store.HashJeton(c.Jeton), c.ID)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return false, err
		}
		res, err = tx.ExecContext(ctx, `UPDATE utilisateurs SET mdp_hash = ? WHERE id = ? AND actif = 1 AND mdp_hash <> ?`, hash, c.ID, mdpInvitation)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return false, err
		}
		for _, q := range []string{
			`UPDATE password_resets SET cancelled_at = ?1 WHERE user_id = ?2 AND used_at IS NULL AND cancelled_at IS NULL`,
			`UPDATE elevations SET expire_le = ?1 WHERE expire_le > ?1
				AND session_hash IN (SELECT jeton_hash FROM sessions_web WHERE utilisateur_id = ?2)`,
			`UPDATE sessions_web SET expire_le = ?1 WHERE utilisateur_id = ?2 AND expire_le > ?1`,
		} {
			if _, err := tx.ExecContext(ctx, q, maintenant, c.ID); err != nil {
				return false, err
			}
		}
		return true, tx.Commit()
	}()
	if err != nil {
		erreurInvitation(w, r, err)
		return
	}
	if !servi {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "reset.error.invalid"))
		return
	}
	if err := journal.Ecrire(ctx, d.DB, &c.ID, c.Nom, nil, "journal.password_reset", c.Email); err != nil {
		log.Printf("utilisateurs: journal : %v", err)
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.CompteSecurite, Quand: time.Now(), SujetID: &c.ID, ActeurID: &c.ID,
		Acteur: c.Nom, Detail: map[string]string{"action": "password_reset"}})
	http.Redirect(w, r, "/login?reset=1", http.StatusSeeOther)
}
