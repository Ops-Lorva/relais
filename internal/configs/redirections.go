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

// Old addresses of the configurations (0.6): each leads with a 301 to a
// page, never to a content. /configs and the comparison: the list of
// sites. A version (/configs/{id}, its downloads, its secrets): the Files
// tab of its site with the converted file highlighted (configs_fichiers)
// if the user sees that site; the file's sheet for a configuration
// without a site, for the admin; otherwise the list of sites, without
// revealing anything. The old actions (POST) no longer exist.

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

// cibleVersion returns the page old version v leads to.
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
