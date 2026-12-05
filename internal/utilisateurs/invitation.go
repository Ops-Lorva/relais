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

// Une invitation est un lien à usage unique, valable 72 h, dont seul le
// hash du jeton est stocké. Le jeton n'est écrit ni au journal ni dans un
// log : il ne vit que dans le mail, ou dans la page qui l'affiche une fois
// à l'admin quand aucun SMTP n'est configuré.
const (
	dureeInvitation  = 72 * time.Hour
	tailleInvitation = 32
)

// ErrDejaAcceptee : le compte a déjà son mot de passe.
var ErrDejaAcceptee = errors.New("invitation déjà acceptée")

// Inviter annule les invitations en cours du compte utilisateurID et en
// crée une nouvelle ; il rend son jeton en clair. parID est l'admin qui
// invite. ErrDejaAcceptee si le compte a déjà un mot de passe.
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

// annulerInvitations annule les invitations en cours du compte.
func annulerInvitations(ctx context.Context, tx *sql.Tx, utilisateurID, maintenant int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE invitations SET annulee_le = ? WHERE utilisateur_id = ? AND utilise_le IS NULL AND annulee_le IS NULL`,
		maintenant, utilisateurID)
	return err
}

// lienInvitation rend l'URL absolue du jeton : sur RELAIS_PUBLIC_URL, ou
// à défaut sur l'hôte de la requête.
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

// inviterCompte invite le compte id au nom de l'admin u : par mail si le
// SMTP est configuré, sinon le lien est rendu pour être affiché une fois.
func inviterCompte(r *http.Request, d *app.Deps, id int64, u *app.Utilisateur) (*cree, error) {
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
	envoyee, err := notifications.EnvoyerInvitation(ctx, d, id, lien)
	if err != nil {
		log.Printf("utilisateurs: mise en file de l'invitation du compte %d : %v", id, err)
	}
	if !envoyee {
		c.Lien = lien
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.invitation_sent", nom+" · "+email); err != nil {
		return nil, err
	}
	return c, nil
}

// messageInvitation rend le bandeau qui suit une invitation partie par mail.
func messageInvitation(ctx context.Context, c *cree) string {
	if c.Lien != "" {
		return ""
	}
	return i18n.TC(ctx, "users.invite.sent", c.Nom)
}

// renvoyer sert POST /users/{id}/invite : nouvelle invitation, l'ancienne
// est annulée.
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

// reinitialiserDeuxFA sert POST /users/{id}/reset-2fa (admin, élévation,
// confirm=1).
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

// invite est le compte d'une invitation valable.
type invite struct {
	ID                 int64
	Nom, Email, Langue string
	Jeton              string
	Message            string
	Ko                 bool
}

// lireInvitation rend le compte de l'invitation valable du jeton ; ok faux
// si le jeton est inconnu, servi, annulé, expiré ou le compte désactivé.
func lireInvitation(ctx context.Context, d *app.Deps, jeton string) (v invite, ok bool, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT u.id, u.nom, u.email, u.langue FROM invitations i JOIN utilisateurs u ON u.id = i.utilisateur_id
		WHERE i.jeton_hash = ? AND i.utilise_le IS NULL AND i.annulee_le IS NULL AND i.expire_le > ? AND u.actif = 1`,
		store.HashJeton(jeton), time.Now().Unix()).Scan(&v.ID, &v.Nom, &v.Email, &v.Langue)
	if errors.Is(err, sql.ErrNoRows) {
		return invite{}, false, nil
	}
	v.Jeton = jeton
	return v, err == nil, err
}

// erreurInvitation logue sans le chemin, qui porte le jeton.
func erreurInvitation(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("utilisateurs: invitation : %v", err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}

// servirInvitation sert GET et POST /invite/{jeton} (public) : l'invité
// choisit son mot de passe, puis doit inscrire un second facteur.
func servirInvitation(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	w.Header().Set("Cache-Control", "no-store")
	// Le jeton est dans le chemin : il ne sort pas du hub. same-origin et
	// non no-referrer, qui ferait envoyer Origin: null au formulaire (refusé)
	// sur un hub servi en http.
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
	switch {
	case len([]rune(mdp)) < minMotDePasse:
		v.Message, v.Ko = i18n.TC(ctx, "users.error.password_short", minMotDePasse), true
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
		// La condition rejoue celle de lireInvitation : deux envois
		// simultanés du même lien n'en servent qu'un.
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
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurCree, Quand: time.Now(), SujetID: &v.ID, ActeurID: &v.ID,
		Acteur: v.Nom, Detail: map[string]string{"nom": v.Nom, "email": v.Email}})
	if err := auth.OuvrirSessionInscription(w, r, d, v.ID); err != nil {
		erreurInvitation(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/security", http.StatusSeeOther)
}
