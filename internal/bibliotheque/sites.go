package bibliotheque

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Dossiers par site : l'arbre d'un site est fait des mêmes dossiers que la
// bibliothèque, marqués de son site_id. Sa racine est l'unique dossier du
// site sans parent, au nom vide (le nom affiché est celui du site) ; elle
// est créée au premier besoin et ne se renomme, ne se déplace ni ne se
// supprime. Un dossier ne change jamais d'arbre (bibliothèque ou site).

var (
	errRacine    = errors.New("bibliotheque: racine d'un site")
	errAutreSite = errors.New("bibliotheque: un dossier ne change pas d'arbre")
)

// RacineSite rend la racine de l'arbre du site, créée au premier appel ;
// errIntrouvable si le site n'existe pas. Aucun droit n'est vérifié : à
// l'appelant de s'assurer que l'utilisateur voit le site.
func RacineSite(ctx context.Context, d *app.Deps, siteID int64) (int64, error) {
	if err := existe(d.DB.QueryRowContext(ctx, `SELECT 1 FROM sites WHERE id = ?`, siteID)); err != nil {
		return 0, err
	}
	// L'index unique dossiers_nom_site rend l'insertion idempotente.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le) VALUES (NULL, '', ?, ?)`,
		siteID, time.Now().Unix()); err != nil {
		return 0, err
	}
	return racineExistante(ctx, d, siteID)
}

// racineExistante rend la racine du site, 0 s'il n'a pas encore d'arbre.
func racineExistante(ctx context.Context, d *app.Deps, siteID int64) (int64, error) {
	var id int64
	err := d.DB.QueryRowContext(ctx, `SELECT id FROM dossiers WHERE site_id = ? AND parent_id IS NULL AND nom = ''`, siteID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// portee rend le site du dossier id (0 = bibliothèque) et s'il en est la
// racine.
func portee(ctx context.Context, d *app.Deps, id int64) (site int64, racine bool, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT IFNULL(site_id, 0), site_id IS NOT NULL AND parent_id IS NULL FROM dossiers WHERE id = ?`, id).
		Scan(&site, &racine)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, errIntrouvable
	}
	return site, racine, err
}

// pasRacine refuse de toucher à la racine d'un site.
func pasRacine(ctx context.Context, d *app.Deps, id int64) error {
	_, racine, err := portee(ctx, d, id)
	if err == nil && racine {
		return errRacine
	}
	return err
}

// Contenu est le premier niveau de l'arbre d'un site, pour sa fiche.
type Contenu struct {
	Racine   int64 // 0 : le site n'a pas encore d'arbre
	Dossiers []Noeud
	Fichiers []Fichier
}

// ContenuSite rend le premier niveau de l'arbre du site sans le créer.
// Aucun droit n'est vérifié : à l'appelant de s'assurer que l'utilisateur
// voit le site.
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
