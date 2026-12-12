package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bastion"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// vuePreferences is Mon compte › Préférences.
type vuePreferences struct {
	Langues     []choixLangue
	Abonnements template.HTML // card of the notifications package
	Ko          bool
}

type vueProfil struct {
	Nom         string
	Cles        []Cle
	Ko          bool
	Identifiant string     // short identifier on the box
	PINLe       int64      // 0: PIN not set
	PINTire     string     // PIN just drawn, displayed this one time only
	PINAChanger bool       // PIN from before the 8-digit rule
	Rebond      *vueRebond // nil: SSH jump disabled
	// SSH config file: current token (nil: none), token just drawn, displayed
	// this one time only, and hub URL for curl.
	Jeton     *jetonConfig
	JetonTire string
	URLHub    string
	// API keys: section shown with the right (ClesAPIPermises), current keys,
	// key just drawn, displayed this one time only.
	ClesAPIPermises bool
	ClesAPI         []cleAPI
	CleAPITiree     string
}

// tires carries the secrets just drawn, displayed only once.
type tires struct{ PIN, Jeton, CleAPI string }

// vueRebond gives what is needed to jump over SSH through the hub.
type vueRebond struct {
	Empreinte  string // of the host key, SHA256:…
	KnownHosts string // known_hosts line; empty without RELAIS_PUBLIC_URL or RELAIS_SSH_HOST
	Hote, Port string
	Saut       string // host[:port] for ssh -J, port omitted if it is 22
}

// rebondSSH returns the SSH jump's view, nil if it is disabled; the
// address and the port are those of Réglages → Réseau, failing that of
// the environment.
func rebondSSH(ctx context.Context, d *app.Deps) (*vueRebond, error) {
	p, err := bastion.LirePublication(ctx, d)
	if err != nil || p.Coupe {
		return nil, err
	}
	pub, err := bastion.CleHote(ctx, d)
	if err != nil {
		return nil, err
	}
	v := &vueRebond{Empreinte: ssh.FingerprintSHA256(pub), Hote: p.Hote, Port: p.PortPublie}
	if v.Hote != "" && v.Port != "" {
		hote := v.Hote
		v.Saut = v.Hote
		if strings.Contains(v.Hote, ":") {
			v.Saut = "[" + v.Hote + "]"
		}
		if v.Port != "22" {
			hote = "[" + v.Hote + "]:" + v.Port
			v.Saut = net.JoinHostPort(v.Hote, v.Port)
		}
		v.KnownHosts = hote + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	}
	return v, nil
}

// choixLangue is a language of the list, named in its own language.
type choixLangue struct {
	Code, Nom string
	Choisie   bool
}

// pageProfil displays the logged-in user's profile, with a message (ko:
// error message).
func pageProfil(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	afficherProfil(w, r, d, code, message, ko, tires{})
}

// afficherProfil is pageProfil with the PIN or the SSH config token that
// have just been drawn.
func afficherProfil(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool, t tires) {
	u := app.UtilisateurDe(r.Context())
	// A key created by the previous request is shown on this page only.
	if r.Method == http.MethodGet && t.CleAPI == "" {
		if t.CleAPI = clesTirees.prendre(u.ID); t.CleAPI != "" {
			w.Header().Set("Cache-Control", "no-store")
		}
	}
	cles, err := clesDe(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	identifiant, err := techniciens.Identifiant(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var pinLe sql.NullInt64
	if err := d.DB.QueryRowContext(r.Context(), `SELECT pin_le FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, u.ID).Scan(&pinLe); err != nil && !errors.Is(err, sql.ErrNoRows) {
		erreurInterne(w, r, err)
		return
	}
	aChanger, err := techniciens.PINAChanger(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	rebond, err := rebondSSH(r.Context(), d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	jeton, err := jetonEnCours(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var clesAPI []cleAPI
	permises := u.Peut(droits.APICles)
	if permises {
		if clesAPI, err = clesAPIDe(r.Context(), d, u.ID); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	urlHub := d.Cfg.URLPublique
	if urlHub == "" {
		urlHub = "https://" + r.Host
	}
	ui.Afficher(w, r, gabarits, "profil", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "ui.account.field"), Nav: "compte.terrain", Message: message,
		Donnees: vueProfil{Nom: u.Nom, Cles: cles, Ko: ko, Identifiant: identifiant, PINLe: pinLe.Int64, PINTire: t.PIN, PINAChanger: aChanger && t.PIN == "", Rebond: rebond,
			Jeton: jeton, JetonTire: t.Jeton, URLHub: urlHub, ClesAPIPermises: permises, ClesAPI: clesAPI, CleAPITiree: t.CleAPI}})
}

// pagePreferences displays Mon compte › Préférences: language (the only
// place where it is chosen), theme, mail notifications.
func pagePreferences(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	courante := i18n.LangueDe(r.Context())
	v := vuePreferences{Ko: ko}
	for _, l := range i18n.Langues {
		v.Langues = append(v.Langues, choixLangue{Code: l, Nom: i18n.T(l, "profile.language.name"), Choisie: l == courante})
	}
	var err error
	// A client receives no notification.
	if !app.UtilisateurDe(r.Context()).IsClient() {
		if v.Abonnements, err = notifications.CarteAbonnements(r, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, gabarits, "preferences", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "ui.account.preferences"), Nav: "compte.preferences",
		Message: message, Donnees: v})
}

func changerMotDePasse(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	ancien, nouveau := r.PostFormValue("ancien"), r.PostFormValue("nouveau")
	var hash string
	if err := d.DB.QueryRowContext(ctx, `SELECT mdp_hash FROM utilisateurs WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		erreurInterne(w, r, err)
		return
	}
	bon, err := auth.CheckCurrentPassword(ctx, d, u.ID, hash, ancien, app.AdresseClient(r, d.Cfg.ProxiesFiables))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	message, errMdp := "", auth.CheckNewPassword(nouveau)
	switch {
	case !bon:
		message = i18n.TC(ctx, "profile.password.wrong")
	case errMdp != nil:
		message = messageErreur(ctx, errMdp)
	case nouveau != r.PostFormValue("confirmation"):
		message = i18n.TC(ctx, "profile.password.mismatch")
	}
	if message != "" {
		auth.AfficherSecurite(w, r, message, http.StatusBadRequest)
		return
	}
	hash, err = auth.HacherMotDePasse(nouveau)
	if err == nil {
		err = remplacerMotDePasse(ctx, d, u.ID, hash, auth.SessionHash(ctx))
	}
	if err == nil {
		auth.CloseEndedWebSockets(ctx, d)
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.password_changed", "")
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.CompteSecurite, Quand: time.Now(), SujetID: &u.ID, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: map[string]string{"action": "password_changed"}})
	auth.AfficherSecurite(w, r, i18n.TC(ctx, "profile.password.changed"), http.StatusOK)
}

// remplacerMotDePasse sets account id's password hash and, as a reset
// does, cancels its live reset links and closes its sessions and their
// elevations, except the current session (hash garder), in one
// transaction.
func remplacerMotDePasse(ctx context.Context, d *app.Deps, id int64, hash, garder string) error {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET mdp_hash = ? WHERE id = ?`, hash, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE password_resets SET cancelled_at = ? WHERE user_id = ? AND used_at IS NULL AND cancelled_at IS NULL`,
		maintenant, id); err != nil {
		return err
	}
	for _, q := range []string{
		`UPDATE elevations SET expire_le = ?1 WHERE expire_le > ?1
			AND session_hash IN (SELECT jeton_hash FROM sessions_web WHERE utilisateur_id = ?2 AND jeton_hash <> ?3)`,
		`UPDATE sessions_web SET expire_le = ?1 WHERE utilisateur_id = ?2 AND jeton_hash <> ?3 AND expire_le > ?1`,
	} {
		if _, err := tx.ExecContext(ctx, q, maintenant, id, garder); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// changerLangue records the logged-in user's language.
func changerLangue(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	langue := r.PostFormValue("langue")
	if !slices.Contains(i18n.Langues, langue) {
		pagePreferences(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.language.unknown"), true)
		return
	}
	_, err := d.DB.ExecContext(ctx, `UPDATE utilisateurs SET langue = ? WHERE id = ?`, langue, u.ID)
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.language_changed", langue)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/preferences", http.StatusSeeOther)
}
