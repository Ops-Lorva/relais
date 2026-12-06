package bibliotheque

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// Garde des dossiers de site : un dossier (et ce qu'il contient) d'un site
// que l'utilisateur ne voit pas n'existe pas pour lui (404), quelle que
// soit la route. Les dossiers de la bibliothèque (site_id nul) sont
// visibles de tout utilisateur connecté, sauf les dossiers sensibles sans
// site (configurations des boîtiers sans site, Résultats › Configurations)
// et ce qu'ils contiennent, réservés aux admins ; l'admin voit tout, un
// compte « tous sites » tous les sites.

// reservesAdmin sélectionne les dossiers sensibles sans site et leurs
// descendants.
const reservesAdmin = `SELECT id FROM (WITH RECURSIVE reserves (id) AS (
		SELECT id FROM dossiers WHERE sensible = 1 AND site_id IS NULL
		UNION
		SELECT x.id FROM dossiers x JOIN reserves r ON x.parent_id = r.id
	) SELECT id FROM reserves)`

// FiltreDossiers rend le fragment SQL (et ses arguments) qui restreint une
// requête sur dossiers, d'alias alias, aux dossiers visibles par u. La
// règle est celle des boîtiers (site nul ou site autorisé), moins les
// dossiers réservés aux admins. Toute liste de fichiers proposés hors de
// la bibliothèque (paramètres de scripts, opérations) le reprend.
func FiltreDossiers(u *app.Utilisateur, alias string) (string, []any) {
	filtre, args := auth.FiltreBoitiers(u, alias)
	if u != nil && u.Peut(droits.BibliothequeGerer) {
		return filtre, args
	}
	col := "id"
	if alias != "" {
		col = alias + ".id"
	}
	return "(" + filtre + " AND " + col + " NOT IN (" + reservesAdmin + "))", args
}

// DossierVisible rend errIntrouvable si le dossier id n'existe pas ou si u
// ne le voit pas.
func DossierVisible(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	filtre, args := FiltreDossiers(u, "")
	return existe(d.DB.QueryRowContext(ctx, `SELECT 1 FROM dossiers WHERE id = ? AND `+filtre, append([]any{id}, args...)...))
}

// FichierVisible rend errIntrouvable si le fichier id n'existe pas ou si u
// ne voit pas son dossier.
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

// dossiersVisibles vérifie chacun des dossiers donnés (nil ignorés).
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
