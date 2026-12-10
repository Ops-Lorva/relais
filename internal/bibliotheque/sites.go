package bibliotheque

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Folders per site: a site's tree is made of the same folders as the
// library, marked with its site_id. Its root is the site's only folder
// without a parent, with an empty name (the displayed name is the
// site's); it is created on first need and is neither renamed, moved nor
// deleted. A folder never changes tree (library or site).

var (
	errRacine    = errors.New("bibliotheque: racine d'un site")
	errAutreSite = errors.New("bibliotheque: un dossier ne change pas d'arbre")
)

// RacineSite returns the root of the site's tree, created on the first
// call; errIntrouvable if the site does not exist. No right is checked:
// up to the caller to make sure the user sees the site.
func RacineSite(ctx context.Context, d *app.Deps, siteID int64) (int64, error) {
	if err := existe(d.DB.QueryRowContext(ctx, `SELECT 1 FROM sites WHERE id = ?`, siteID)); err != nil {
		return 0, err
	}
	// The unique index dossiers_nom_site makes the insert idempotent.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le) VALUES (NULL, '', ?, ?)`,
		siteID, time.Now().Unix()); err != nil {
		return 0, err
	}
	return racineExistante(ctx, d, siteID)
}

// racineExistante returns the site's root, 0 if it has no tree yet.
func racineExistante(ctx context.Context, d *app.Deps, siteID int64) (int64, error) {
	var id int64
	err := d.DB.QueryRowContext(ctx, `SELECT id FROM dossiers WHERE site_id = ? AND parent_id IS NULL AND nom = ''`, siteID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// portee returns the site of folder id (0 = library) and whether it is
// its root.
func portee(ctx context.Context, d *app.Deps, id int64) (site int64, racine bool, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT IFNULL(site_id, 0), site_id IS NOT NULL AND parent_id IS NULL FROM dossiers WHERE id = ?`, id).
		Scan(&site, &racine)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, errIntrouvable
	}
	return site, racine, err
}

// pasRacine refuses to touch a site's root.
func pasRacine(ctx context.Context, d *app.Deps, id int64) error {
	_, racine, err := portee(ctx, d, id)
	if err == nil && racine {
		return errRacine
	}
	return err
}

// Contenu is the first level of a site's tree, for its sheet.
type Contenu struct {
	Racine   int64 // 0: the site has no tree yet
	Dossiers []Noeud
	Fichiers []Fichier
}

// ContenuSite returns the first level of the site's tree without creating
// it. No right is checked: up to the caller to make sure the user sees
// the site.
func ContenuSite(ctx context.Context, d *app.Deps, siteID int64) (Contenu, error) {
	var c Contenu
	var err error
	if c.Racine, err = racineExistante(ctx, d, siteID); err != nil || c.Racine == 0 {
		return c, err
	}
	liste, err := arbreOu(ctx, d, "d.site_id = ?", []any{siteID}, 0)
	if err != nil {
		return c, err
	}
	for _, n := range liste {
		if n.Parent == c.Racine {
			c.Dossiers = append(c.Dossiers, n)
		}
	}
	c.Fichiers, err = fichiersDuDossier(ctx, d, c.Racine)
	return c, err
}
