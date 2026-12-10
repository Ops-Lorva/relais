// Package anciennes serves the old addresses of the inventory (0.6,
// milestones 5 and 6), removed in 0.7: each one leads with a 301 to a
// page that exists, chosen within the user's rights, never a 404. A
// device sheet (/equipment/{id}, its storage) leads to the box's terminal
// on the device's connection, read from archive_equipements (console
// port, otherwise address declared on the box) if the user sees the box;
// otherwise to its site's sheet if they see it; otherwise to the list of
// boxes. Nothing is revealed outside the rights. The old actions (POST)
// are no longer mounted: 404.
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

// Register mounts the redirects of the inventory's old pages.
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
	// /sites/{id}/equipment is a page again: the Equipment tab of the site's
	// documentation (internal/docsite).
}

// id reads a positive identifier; 0 otherwise.
func id(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// boitierVisible says whether u sees the non-revoked box.
func boitierVisible(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) (bool, error) {
	filtre, args := auth.FiltreBoitiers(u, "")
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM boitiers WHERE id = ? AND revoque_le IS NULL AND `+filtre,
		append([]any{boitierID}, args...)...).Scan(&n)
	return n > 0, err
}

// cibleListe: /equipment?device=X leads to box X if it is visible.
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

// cibleEquipement returns the page the archived device's sheet leads to.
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

// connexionDe returns the terminal's c parameter for device e of the box:
// its console port ("console1"), otherwise an address declared on the
// box that is its own ("ssh:192.0.2.12"); "" otherwise.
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
