package utilisateurs

// SSH config file of the profile: downloaded in session
// (/profile/ssh-config) or by curl with a personal token (/ssh-config),
// which serves only for it.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/bastion"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/techniciens"
)

// fichierConfig is the path where the profile's curl command saves the
// file; it is reread there as known_hosts.
const fichierConfig = "~/.ssh/relais.conf"

// Token reads allowed per address (a /64 in IPv6) and per minute, token
// good or bad.
const (
	lecturesMax     = 10
	lecturesFenetre = time.Minute
)

// jetonConfig is the user's current token, without its secret.
type jetonConfig struct {
	ID        int64
	CreeLe    int64
	UtiliseLe sql.NullInt64
}

// jetonEnCours returns the user's non-revoked token, nil if they have none.
func jetonEnCours(ctx context.Context, d *app.Deps, utilisateurID int64) (*jetonConfig, error) {
	j := &jetonConfig{}
	err := d.DB.QueryRowContext(ctx, `SELECT id, cree_le, utilise_le FROM jetons_config_ssh WHERE utilisateur_id = ? AND revoque_le IS NULL`, utilisateurID).
		Scan(&j.ID, &j.CreeLe, &j.UtiliseLe)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// telechargerConfig serves the file to the logged-in user.
func telechargerConfig(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	servirConfig(w, r, d, app.UtilisateurDe(r.Context()), i18n.LangueDe(r.Context()))
}

// servirConfig writes u's file as an attachment; 409 if the jump is off
// or without a published address.
func servirConfig(w http.ResponseWriter, r *http.Request, d *app.Deps, u *app.Utilisateur, langue string) bool {
	ctx := r.Context()
	login, err := techniciens.Identifiant(ctx, d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return false
	}
	b, err := bastion.ConfigSSH(ctx, d, u, login, fichierConfig, langue)
	if errors.Is(err, bastion.ErrSansRebond) {
		http.Error(w, i18n.T(langue, "profile.ssh_config.unavailable"), http.StatusConflict)
		return false
	}
	if err != nil {
		erreurInterne(w, r, err)
		return false
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="relais.conf"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
	return true
}

// limiteurLectures counts the token reads per address, over a sliding
// window.
type limiteurLectures struct {
	mu      sync.Mutex
	lecture map[string][]time.Time
}

func (l *limiteurLectures) permettre(cle string, maintenant time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	limite := maintenant.Add(-lecturesFenetre)
	if l.lecture == nil || len(l.lecture) > 10000 {
		l.lecture = map[string][]time.Time{}
	}
	recentes := l.lecture[cle][:0]
	for _, t := range l.lecture[cle] {
		if t.After(limite) {
			recentes = append(recentes, t)
		}
	}
	if len(recentes) >= lecturesMax {
		l.lecture[cle] = recentes
		return false
	}
	l.lecture[cle] = append(recentes, maintenant)
	return true
}

// lireParJeton serves GET /ssh-config, outside a session: the personal
// token in an "Authorization: Bearer" header. Disabled account, revoked
// or unknown token: 401. Each read is logged with the token's number.
func lireParJeton(w http.ResponseWriter, r *http.Request, d *app.Deps, lim *limiteurLectures) {
	ctx := r.Context()
	if !lim.permettre(app.CleLimite(app.AdresseClient(r, d.Cfg.ProxiesFiables)), time.Now()) {
		http.Error(w, i18n.TC(ctx, "auth.error.too_many"), http.StatusTooManyRequests)
		return
	}
	jeton, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	jeton = strings.TrimSpace(jeton)
	refus := func() {
		w.Header().Set("WWW-Authenticate", `Bearer realm="relais"`)
		http.Error(w, i18n.TC(ctx, "profile.ssh_config.refused"), http.StatusUnauthorized)
	}
	if !ok || jeton == "" {
		refus()
		return
	}
	var jetonID int64
	var langue string
	u := &app.Utilisateur{}
	err := d.DB.QueryRowContext(ctx, `SELECT j.id, u.id, u.nom, u.email, u.role, (SELECT droits FROM utilisateur_droits WHERE utilisateur_id = u.id), u.tous_sites, u.langue
		FROM jetons_config_ssh j JOIN utilisateurs u ON u.id = j.utilisateur_id
		WHERE j.hash = ? AND j.revoque_le IS NULL AND u.actif = 1`, store.HashJeton(jeton)).
		Scan(&jetonID, &u.ID, &u.Nom, &u.Email, &u.Role, &u.Droits, &u.TousSites, &langue)
	if errors.Is(err, sql.ErrNoRows) {
		refus()
		return
	}
	if err == nil && !u.TousSites && !u.EstAdmin() {
		u.Sites, err = sitesDe(ctx, d.DB, u.ID)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !servirConfig(w, r, d, u, langue) {
		return
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE jetons_config_ssh SET utilise_le = ? WHERE id = ?`, time.Now().Unix(), jetonID); err != nil {
		log.Printf("utilisateurs: jeton de config SSH %d : %v", jetonID, err)
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.ssh_config_downloaded", "#"+strconv.FormatInt(jetonID, 10)); err != nil {
		log.Printf("utilisateurs: journal : %v", err)
	}
}

// creerJetonConfig draws a token for the logged-in user, revokes the
// previous one and displays the new one, only once.
func creerJetonConfig(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	brut := make([]byte, 32)
	if _, err := rand.Read(brut); err != nil {
		erreurInterne(w, r, err)
		return
	}
	jeton := base64.RawURLEncoding.EncodeToString(brut)
	maintenant := time.Now().Unix()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer tx.Rollback()
	var id int64
	_, err = tx.ExecContext(ctx, `UPDATE jetons_config_ssh SET revoque_le = ? WHERE utilisateur_id = ? AND revoque_le IS NULL`, maintenant, u.ID)
	if err == nil {
		var res sql.Result
		res, err = tx.ExecContext(ctx, `INSERT INTO jetons_config_ssh (utilisateur_id, hash, cree_le) VALUES (?, ?, ?)`, u.ID, store.HashJeton(jeton), maintenant)
		if err == nil {
			id, err = res.LastInsertId()
		}
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.ssh_config_token_created", "#"+strconv.FormatInt(id, 10))
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	afficherProfil(w, r, d, http.StatusOK, i18n.TC(ctx, "profile.ssh_config.token_created"), false, tires{Jeton: jeton})
}

// revoquerJetonConfig revokes the logged-in user's current token.
func revoquerJetonConfig(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	j, err := jetonEnCours(ctx, d, u.ID)
	if err == nil && j != nil {
		_, err = d.DB.ExecContext(ctx, `UPDATE jetons_config_ssh SET revoque_le = ? WHERE id = ? AND revoque_le IS NULL`, time.Now().Unix(), j.ID)
		if err == nil {
			err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.ssh_config_token_revoked", "#"+strconv.FormatInt(j.ID, 10))
		}
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/field", http.StatusSeeOther)
}
