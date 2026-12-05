package configs

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Anciennes adresses des configurations (0.6) : chacune mène en 301 à une
// page, jamais à un contenu. /configs et la comparaison : la liste des
// sites. Une version (/configs/{id}, ses téléchargements, ses secrets) :
// l'onglet Fichiers de son site avec le fichier converti en évidence
// (configs_fichiers) si l'utilisateur voit ce site ; la fiche du fichier
// pour une configuration sans site, à l'admin ; sinon la liste des sites, sans rien
// révéler. Les anciennes actions (POST) n'existent plus.

const versSites = "/sites"

func monterRedirections(mux *http.ServeMux, d *app.Deps) {
	liste := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, versSites, http.StatusMovedPermanently)
	}
	version := func(w http.ResponseWriter, r *http.Request) {
		cible, err := cibleVersion(r.Context(), d, app.UtilisateurDe(r.Context()), r.PathValue("id"))
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		http.Redirect(w, r, cible, http.StatusMovedPermanently)
	}
	mux.HandleFunc("GET /configs", liste)
	mux.HandleFunc("GET /configs/compare", liste)
	mux.HandleFunc("GET /configs/{id}", version)
	mux.HandleFunc("GET /configs/{id}/download", version)
	mux.HandleFunc("GET /configs/{id}/download/clear", version)
	mux.HandleFunc("GET /configs/{id}/secrets", version)
}

// cibleVersion rend la page où mène l'ancienne version v.
func cibleVersion(ctx context.Context, d *app.Deps, u *app.Utilisateur, v string) (string, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return versSites, nil
	}
	var fichier int64
	var site sql.NullInt64
	err = d.DB.QueryRowContext(ctx, `SELECT f.id, o.site_id FROM configs_fichiers c JOIN fichiers f ON f.id = c.fichier_id
		JOIN dossiers o ON o.id = f.dossier_id WHERE c.config_id = ?`, id).Scan(&fichier, &site)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return versSites, nil
	case err != nil:
		return "", err
	case !site.Valid && u.EstAdmin():
		return "/library/files/" + strconv.FormatInt(fichier, 10), nil
	case !site.Valid:
		return versSites, nil
	case !auth.PeutVoirSite(u, &site.Int64):
		return versSites, nil
	}
	return "/sites/" + strconv.FormatInt(site.Int64, 10) + "/files?f=" + strconv.FormatInt(fichier, 10), nil
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("configs: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
