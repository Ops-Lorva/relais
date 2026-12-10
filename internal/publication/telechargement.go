package publication

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// HandlerTelechargement serves GET /agent/v1/scripts/{slug}/{version}:
// the box, authenticated by its token, downloads the archive of a signed
// script, published to it or launched on it from the hub (decision 6: a
// hub execution of this script on this box). 404 otherwise, as for an
// unknown script.
func HandlerTelechargement(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		boitierID, _, ok := tunnel.BoitierDuJeton(w, r, d)
		if !ok {
			return
		}
		ctx := r.Context()
		id, p, err := scannerSigne(d.DB.QueryRowContext(ctx, requeteSignes+` AND s.slug = ? AND s.version = ?`,
			r.PathValue("slug"), r.PathValue("version")))
		if err == nil {
			ok, err = permis(ctx, d, boitierID, id, p)
		}
		if err != nil || !ok {
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				logf("téléchargement %s@%s : %v", r.PathValue("slug"), r.PathValue("version"), err)
			}
			http.NotFound(w, r)
			return
		}
		s, err := lireScript(ctx, d, id)
		var b []byte
		if err == nil {
			b, err = s.archive(d)
		}
		if err != nil {
			logf("téléchargement %s@%s : %v", p.Slug, p.Version, err)
			http.Error(w, "erreur interne", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
}

// permis says whether the box can download signed script id (p):
// published to it, or launched on it from the hub.
func permis(ctx context.Context, d *app.Deps, boitierID, id int64, p agentproto.ScriptPublie) (bool, error) {
	l, err := Liste(ctx, d, boitierID)
	if err != nil {
		return false, err
	}
	for _, q := range l {
		if q.Slug == p.Slug && q.Version == p.Version {
			return true, nil
		}
	}
	var n int
	err = d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE boitier_id = ? AND script_id = ? AND local = 0 AND origine = 'hub'`,
		boitierID, id).Scan(&n)
	return n > 0, err
}
