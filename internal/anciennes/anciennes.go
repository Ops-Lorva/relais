// Package anciennes sert les anciennes adresses de l'inventaire (0.6,
// jalons 5 et 6), retiré en 0.7 : chacune mène en 301 à une page qui
// existe, choisie dans les droits de l'utilisateur, jamais une 404. Une
// fiche d'équipement (/equipment/{id}, son stockage) mène au terminal du
// boîtier sur la connexion de l'équipement, lue dans archive_equipements
// (port console, sinon adresse déclarée sur le boîtier) si l'utilisateur
// voit le boîtier ; sinon à la fiche de son site s'il le voit ; sinon à
// la liste des boîtiers. Rien n'est révélé hors des droits. Les anciennes
// actions (POST) ne sont plus montées : 404.
package anciennes

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

const versBoitiers = "/devices"

// Register monte les redirections des anciennes pages de l'inventaire.
func Register(mux *http.ServeMux, d *app.Deps) {
	rediriger := func(w http.ResponseWriter, r *http.Request, cible string, err error) {
		if err != nil {
			log.Printf("anciennes: %s : %v", r.URL.Path, err)
			ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
			return
		}
		http.Redirect(w, r, cible, http.StatusMovedPermanently)
	}
	mux.HandleFunc("GET /equipment", func(w http.ResponseWriter, r *http.Request) {
		cible, err := cibleListe(r.Context(), d, app.UtilisateurDe(r.Context()), r.URL.Query().Get("device"))
		rediriger(w, r, cible, err)
	})
	fiche := func(w http.ResponseWriter, r *http.Request) {
		cible, err := cibleEquipement(r.Context(), d, app.UtilisateurDe(r.Context()), r.PathValue("id"))
		rediriger(w, r, cible, err)
	}
	mux.HandleFunc("GET /equipment/{id}", fiche)
	mux.HandleFunc("GET /equipment/{id}/storage", fiche)
	mux.HandleFunc("GET /sites/{id}/equipment", func(w http.ResponseWriter, r *http.Request) {
		cible := "/sites"
		if id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); err == nil && id > 0 {
			cible += "/" + strconv.FormatInt(id, 10)
		}
		rediriger(w, r, cible, nil)
	})
	// Ajout à la main d'un équipement au site : retiré, 404 (pas 405).
	mux.HandleFunc("POST /sites/{id}/equipment", http.NotFound)
}

// id lit un identifiant positif ; 0 sinon.
func id(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// boitierVisible dit si u voit le boîtier non révoqué.
func boitierVisible(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) (bool, error) {
	filtre, args := auth.FiltreBoitiers(u, "")
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM boitiers WHERE id = ? AND revoque_le IS NULL AND `+filtre,
		append([]any{boitierID}, args...)...).Scan(&n)
	return n > 0, err
}

// cibleListe : /equipment?device=X mène au boîtier X s'il est visible.
func cibleListe(ctx context.Context, d *app.Deps, u *app.Utilisateur, device string) (string, error) {
	b := id(device)
	if b == 0 {
		return versBoitiers, nil
	}
	ok, err := boitierVisible(ctx, d, u, b)
	if err != nil || !ok {
		return versBoitiers, err
	}
	return versBoitiers + "/" + strconv.FormatInt(b, 10), nil
}

// cibleEquipement rend la page où mène la fiche de l'équipement archivé.
func cibleEquipement(ctx context.Context, d *app.Deps, u *app.Utilisateur, v string) (string, error) {
	e := id(v)
	if e == 0 {
		return versBoitiers, nil
	}
	var boitier, site sql.NullInt64
	var port, adresse sql.NullString
	err := d.DB.QueryRowContext(ctx, `SELECT boitier_id, site_id, port_id, adresse_gestion FROM archive_equipements WHERE id = ?`, e).
		Scan(&boitier, &site, &port, &adresse)
	if errors.Is(err, sql.ErrNoRows) {
		return versBoitiers, nil
	}
	if err != nil {
		return "", err
	}
	if boitier.Valid {
		ok, err := boitierVisible(ctx, d, u, boitier.Int64)
		if err != nil {
			return "", err
		}
		if ok {
			cible := versBoitiers + "/" + strconv.FormatInt(boitier.Int64, 10) + "/terminal"
			c, err := connexionDe(ctx, d, e, boitier.Int64, port.String, adresse.String)
			if err != nil {
				return "", err
			}
			if c != "" {
				cible += "?c=" + url.QueryEscape(c)
			}
			return cible, nil
		}
	}
	if site.Valid && auth.PeutVoirSite(u, &site.Int64) {
		return "/sites/" + strconv.FormatInt(site.Int64, 10), nil
	}
	return versBoitiers, nil
}

// connexionDe rend le paramètre c du terminal pour l'équipement e du
// boîtier : son port console (« console1 »), sinon une adresse déclarée
// sur le boîtier qui est la sienne (« ssh:192.0.2.12 ») ; "" sinon.
func connexionDe(ctx context.Context, d *app.Deps, e, boitierID int64, port, adresse string) (string, error) {
	if port != "" {
		return port, nil
	}
	err := d.DB.QueryRowContext(ctx, `SELECT port_id FROM archive_equipement_connexions
		WHERE equipement_id = ? AND type = 'console' AND boitier_id = ? AND port_id IS NOT NULL ORDER BY IFNULL(vu_le, 0) DESC LIMIT 1`,
		e, boitierID).Scan(&port)
	if err == nil {
		return port, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var c string
	err = d.DB.QueryRowContext(ctx, `SELECT type || ':' || adresse FROM connexions_declarees WHERE boitier_id = ? AND retiree_le IS NULL
		AND (adresse = ? OR adresse IN (SELECT adresse FROM archive_equipement_connexions WHERE equipement_id = ? AND adresse IS NOT NULL))
		ORDER BY type = 'ssh' DESC, id LIMIT 1`, boitierID, adresse, e).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return c, err
}
