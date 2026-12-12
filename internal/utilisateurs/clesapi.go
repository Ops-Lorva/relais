package utilisateurs

// API keys of the profile: they open the hub's MCP server (POST /mcp, mcp
// package) on behalf of the account, with its rights and its sites.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/clirequests"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// prefixeCleAPI starts every API key: it makes it recognisable in a
// configuration file or a leak.
const prefixeCleAPI = "rls_"

// nomCleMax bounds a key's name, in characters.
const nomCleMax = 60

// cleAPI is a current key of the user, without its secret. GoUntil: end
// of its Go mode (clirequests), 0 when off.
type cleAPI struct {
	ID        int64
	Nom       string
	CreeLe    int64
	UtiliseLe sql.NullInt64
	ExpireLe  sql.NullInt64 // NULL: never
	GoUntil   int64
}

// expirations are the lifetimes offered at a key's creation, in days;
// none (the default) keeps it until it is revoked.
var expirations = []int{30, 90, 365}

// Expirations returns the offered lifetimes, for the template.
func (vueProfil) Expirations() []int { return expirations }

// expirationPostee reads the "expire" field: 0 for none, otherwise one
// of expirations; false for anything else.
func expirationPostee(v string) (int, bool) {
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && slices.Contains(expirations, n)
}

// goDurations are the Go mode durations offered, in hours; the default
// is clirequests.DefaultGoDuration.
var goDurations = []int{1, 4, 8, 24}

// GoDurations returns the offered durations, for the template.
func (cleAPI) GoDurations() []int { return goDurations }

// GoDefault returns the default duration in hours, for the template.
func (cleAPI) GoDefault() int { return int(clirequests.DefaultGoDuration / time.Hour) }

// clesAPIDe returns the user's non-revoked keys, from the most recent to
// the oldest.
func clesAPIDe(ctx context.Context, d *app.Deps, utilisateurID int64) ([]cleAPI, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, cree_le, utilise_le, expires_at FROM cles_api WHERE utilisateur_id = ? AND revoque_le IS NULL ORDER BY cree_le DESC, id DESC`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []cleAPI
	for rows.Next() {
		var c cleAPI
		if err := rows.Scan(&c.ID, &c.Nom, &c.CreeLe, &c.UtiliseLe, &c.ExpireLe); err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range l {
		if _, l[i].GoUntil, err = clirequests.GoActive(ctx, d, l[i].ID); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// creerCleAPI draws a named key for the logged-in user and displays it,
// only once. The other keys stay.
func creerCleAPI(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	nom := strings.TrimSpace(r.PostFormValue("nom"))
	if nom == "" || len([]rune(nom)) > nomCleMax {
		pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.api_keys.error.name"), true)
		return
	}
	jours, ok := expirationPostee(r.PostFormValue("expire"))
	if !ok {
		pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.api_keys.error.expiry"), true)
		return
	}
	brut := make([]byte, 32)
	if _, err := rand.Read(brut); err != nil {
		erreurInterne(w, r, err)
		return
	}
	cle := prefixeCleAPI + base64.RawURLEncoding.EncodeToString(brut)
	maintenant := time.Now()
	var expire any
	if jours > 0 {
		expire = maintenant.AddDate(0, 0, jours).Unix()
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le, expires_at) VALUES (?, ?, ?, ?, ?)`,
		u.ID, nom, store.HashJeton(cle), maintenant.Unix(), expire)
	var id int64
	if err == nil {
		id, err = res.LastInsertId()
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.api_key_created", "#"+strconv.FormatInt(id, 10)+" "+nom)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Post/redirect/get: the key is handed to the next page view only, so
	// reloading the page neither shows it again nor creates another key.
	clesTirees.garder(u.ID, cle)
	http.Redirect(w, r, "/account/field", http.StatusSeeOther)
}

// clesTirees holds a freshly created API key until its owner's next
// profile page, at most cleTireeDuree: shown once, never stored in clear.
var clesTirees = &tirees{m: map[int64]tiree{}}

const cleTireeDuree = 2 * time.Minute

type tiree struct {
	cle    string
	expire time.Time
}

type tirees struct {
	mu sync.Mutex
	m  map[int64]tiree
}

func (t *tirees) garder(utilisateurID int64, cle string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.m[utilisateurID] = tiree{cle, time.Now().Add(cleTireeDuree)}
}

// prendre returns the pending key of the user and forgets it.
func (t *tirees) prendre(utilisateurID int64) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	x, ok := t.m[utilisateurID]
	delete(t.m, utilisateurID)
	if !ok || time.Now().After(x.expire) {
		return ""
	}
	return x.cle
}

// revoquerCleAPI revokes key {id} of the logged-in user; someone else's,
// revoked or unknown: 404.
func revoquerCleAPI(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id := idChemin(r)
	var nom string
	err := d.DB.QueryRowContext(ctx, `UPDATE cles_api SET revoque_le = ? WHERE id = ? AND utilisateur_id = ? AND revoque_le IS NULL RETURNING nom`,
		time.Now().Unix(), id, u.ID).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "profile.api_keys.error.not_found"))
		return
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.api_key_revoked", "#"+strconv.FormatInt(id, 10)+" "+nom)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/field", http.StatusSeeOther)
}

// activerGo turns Go mode on for key {id} of the logged-in user, for the
// chosen duration in hours (goDurations; the default without one). The
// route requires the elevation (a passkey session passes as is). Someone
// else's key, revoked or unknown: 404.
func activerGo(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	dur := clirequests.DefaultGoDuration
	if v := r.PostFormValue("duration"); v != "" {
		h, err := strconv.Atoi(v)
		if err != nil || !slices.Contains(goDurations, h) {
			ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "profile.api_keys.error.go_duration"))
			return
		}
		dur = time.Duration(h) * time.Hour
	}
	id := idChemin(r)
	until, err := clirequests.EnableGo(ctx, d, id, u.ID, u.ID, dur)
	if errors.Is(err, clirequests.ErrNotFound) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "profile.api_keys.error.not_found"))
		return
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.api_key_go_on", "#"+strconv.FormatInt(id, 10)+" "+nomCle(ctx, d, id)+
			" · "+time.Unix(until, 0).UTC().Format(time.RFC3339))
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/field", http.StatusSeeOther)
}

// couperGo turns Go mode off for key {id} of the logged-in user; someone
// else's or unknown: 404.
func couperGo(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id := idChemin(r)
	err := clirequests.DisableGo(ctx, d, id, u.ID)
	if errors.Is(err, clirequests.ErrNotFound) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "profile.api_keys.error.not_found"))
		return
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.api_key_go_off", "#"+strconv.FormatInt(id, 10)+" "+nomCle(ctx, d, id))
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/field", http.StatusSeeOther)
}

// nomCle returns the name of key id, for the journal.
func nomCle(ctx context.Context, d *app.Deps, id int64) string {
	var nom string
	if err := d.DB.QueryRowContext(ctx, `SELECT nom FROM cles_api WHERE id = ?`, id).Scan(&nom); err != nil {
		return "?"
	}
	return nom
}
