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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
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

// cleAPI is a current key of the user, without its secret.
type cleAPI struct {
	ID        int64
	Nom       string
	CreeLe    int64
	UtiliseLe sql.NullInt64
}

// clesAPIDe returns the user's non-revoked keys, from the most recent to
// the oldest.
func clesAPIDe(ctx context.Context, d *app.Deps, utilisateurID int64) ([]cleAPI, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, cree_le, utilise_le FROM cles_api WHERE utilisateur_id = ? AND revoque_le IS NULL ORDER BY cree_le DESC, id DESC`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []cleAPI
	for rows.Next() {
		var c cleAPI
		if err := rows.Scan(&c.ID, &c.Nom, &c.CreeLe, &c.UtiliseLe); err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, rows.Err()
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
	brut := make([]byte, 32)
	if _, err := rand.Read(brut); err != nil {
		erreurInterne(w, r, err)
		return
	}
	cle := prefixeCleAPI + base64.RawURLEncoding.EncodeToString(brut)
	res, err := d.DB.ExecContext(ctx, `INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, ?, ?, ?)`, u.ID, nom, store.HashJeton(cle), time.Now().Unix())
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
