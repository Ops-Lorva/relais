package bibliotheque

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// Guard of the site folders: a folder (and what it contains) of a site
// the user does not see does not exist for them (404), whatever the
// route. The library folders (site_id null) are visible to every logged-in
// user, except the sensitive folders without a site (configurations of
// boxes without a site, Résultats › Configurations) and what they
// contain, reserved for admins; the admin sees everything, an "all sites"
// account all the sites.

// reservesAdmin selects the sensitive folders without a site and their
// descendants.
const reservesAdmin = `SELECT id FROM (WITH RECURSIVE reserves (id) AS (
		SELECT id FROM dossiers WHERE sensible = 1 AND site_id IS NULL
		UNION
		SELECT x.id FROM dossiers x JOIN reserves r ON x.parent_id = r.id
	) SELECT id FROM reserves)`

// FiltreDossiers returns the SQL fragment (and its arguments) that
// restricts a query on dossiers, with alias alias, to the folders visible
// to u. The rule is the boxes' (null site or allowed site), minus the
// site folders without fichiers.site and the folders reserved for admins.
// Every list of files offered outside the library (script parameters,
// operations) reuses it.
func FiltreDossiers(u *app.Utilisateur, alias string) (string, []any) {
	filtre, args := auth.FiltreBoitiers(u, alias)
	col, site := "id", "site_id"
	if alias != "" {
		col, site = alias+".id", alias+".site_id"
	}
	if u != nil && !u.Peut(droits.FichiersSite) {
		filtre = "(" + filtre + " AND " + site + " IS NULL)"
	}
	if u != nil && u.Peut(droits.BibliothequeGerer) {
		return filtre, args
	}
	return "(" + filtre + " AND " + col + " NOT IN (" + reservesAdmin + "))", args
}

// DossierVisible returns errIntrouvable if folder id does not exist or if
// u does not see it.
func DossierVisible(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	filtre, args := FiltreDossiers(u, "")
	return existe(d.DB.QueryRowContext(ctx, `SELECT 1 FROM dossiers WHERE id = ? AND `+filtre, append([]any{id}, args...)...))
}

// FichierVisible returns errIntrouvable if file id does not exist or if u
// does not see its folder.
func FichierVisible(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	filtre, args := FiltreDossiers(u, "d")
	return existe(d.DB.QueryRowContext(ctx, `SELECT 1 FROM fichiers f JOIN dossiers d ON d.id = f.dossier_id WHERE f.id = ? AND `+filtre,
		append([]any{id}, args...)...))
}

func existe(row *sql.Row) error {
	var un int
	err := row.Scan(&un)
	if errors.Is(err, sql.ErrNoRows) {
		return errIntrouvable
	}
	return err
}

// dossiersVisibles checks each of the given folders (nil ones ignored).
func dossiersVisibles(ctx context.Context, d *app.Deps, u *app.Utilisateur, ids ...*int64) error {
	for _, id := range ids {
		if id == nil {
			continue
		}
		if err := DossierVisible(ctx, d, u, *id); err != nil {
			return err
		}
	}
	return nil
}
