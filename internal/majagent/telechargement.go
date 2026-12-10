package majagent

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// HandlerTelechargement serves GET /agent/v1/updates/{id}: the box,
// authenticated by its token, downloads the package targeted for it
// (signed, of its architecture, of its target version). 404 otherwise, as
// for an unknown package.
func HandlerTelechargement(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		boitierID, _, ok := tunnel.BoitierDuJeton(w, r, d)
		if !ok {
			return
		}
		ctx := r.Context()
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var p Paquet
		if err == nil {
			p, err = lirePaquet(ctx, d, id)
		}
		var cible, arch string
		if err == nil {
			err = d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_cible, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&cible)
		}
		if err == nil {
			arch, err = archBoitier(ctx, d, boitierID)
		}
		if err != nil || !p.Signe() || p.Version != strings.TrimPrefix(cible, "v") || p.Arch != arch {
			if err != nil && !errors.Is(err, ErrIntrouvable) && !errors.Is(err, strconv.ErrSyntax) {
				logf("téléchargement %s : %v", r.PathValue("id"), err)
			}
			http.NotFound(w, r)
			return
		}
		b, err := p.contenu(d)
		if err == nil && int64(len(b)) != p.Taille {
			err = errors.New("taille relue différente")
		}
		if err != nil {
			logf("téléchargement %s %s : %v", p.Version, p.Arch, err)
			http.Error(w, "erreur interne", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.debian.binary-package")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
}
