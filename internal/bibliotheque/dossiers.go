package bibliotheque

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ncruces/go-sqlite3"

	"github.com/Ops-Lorva/relais/internal/app"
)

var (
	errNom         = errors.New("bibliotheque: nom invalide")
	errDoublon     = errors.New("bibliotheque: ce nom existe déjà")
	errDeplacement = errors.New("bibliotheque: déplacement impossible")
	errIntrouvable = errors.New("bibliotheque: introuvable")
)

// nomMax est la longueur maximale d'un nom de dossier ou de fichier, en caractères.
const nomMax = 200

// nettoyerNom garde la base du nom (sans chemin, quel que soit le
// séparateur) et refuse les noms vides, « . », « .. », trop longs ou
// porteurs de caractères de contrôle.
func nettoyerNom(nom string) (string, error) {
	nom = path.Base(strings.ReplaceAll(nom, `\`, "/"))
	nom = strings.TrimSpace(nom)
	switch {
	case nom == "" || nom == "." || nom == ".." || nom == "/":
		return "", errNom
	case !utf8.ValidString(nom) || utf8.RuneCountInString(nom) > nomMax:
		return "", errNom
	case strings.IndexFunc(nom, unicode.IsControl) >= 0:
		return "", errNom
	}
	return nom, nil
}

// estDoublon dit si err vient d'un index unique (nom déjà pris).
func estDoublon(err error) bool {
	return errors.Is(err, sqlite3.CONSTRAINT_UNIQUE)
}

// CreerDossier crée un dossier sous parentID (nil = racine de la
// bibliothèque) ; sous un dossier de site, il appartient à ce site.
func CreerDossier(ctx context.Context, d *app.Deps, parentID *int64, nom string) (int64, error) {
	nom, err := nettoyerNom(nom)
	if err != nil {
		return 0, err
	}
	if parentID != nil {
		if err := dossierExiste(ctx, d, *parentID); err != nil {
			return 0, err
		}
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO dossiers (parent_id, nom, site_id, cree_le)
		VALUES (?, ?, (SELECT site_id FROM dossiers WHERE id = ?), ?)`, parentID, nom, parentID, time.Now().Unix())
	if estDoublon(err) {
		return 0, errDoublon
	}
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func dossierExiste(ctx context.Context, d *app.Deps, id int64) error {
	var un int
	err := d.DB.QueryRowContext(ctx, `SELECT 1 FROM dossiers WHERE id = ?`, id).Scan(&un)
	if errors.Is(err, sql.ErrNoRows) {
		return errIntrouvable
	}
	return err
}

// nomDossier rend le nom du dossier id, errIntrouvable s'il n'existe pas.
func nomDossier(ctx context.Context, d *app.Deps, id int64) (string, error) {
	var nom string
	err := d.DB.QueryRowContext(ctx, `SELECT nom FROM dossiers WHERE id = ?`, id).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errIntrouvable
	}
	return nom, err
}

// renommerDossier renomme le dossier id et rend son ancien et son nouveau
// nom, pour le journal.
func renommerDossier(ctx context.Context, d *app.Deps, id int64, nom string) (avant, apres string, err error) {
	if apres, err = nettoyerNom(nom); err != nil {
		return "", "", err
	}
	if err = pasRacine(ctx, d, id); err != nil {
		return "", "", err
	}
	if avant, err = nomDossier(ctx, d, id); err != nil {
		return "", "", err
	}
	return avant, apres, modifier(d.DB.ExecContext(ctx, `UPDATE dossiers SET nom = ? WHERE id = ?`, apres, id))
}

// deplacerDossier place le dossier id sous parentID (nil = racine) ; un
// dossier ne va ni dans lui-même ni dans un de ses descendants. Il rend le
// nom du dossier et celui de sa destination (« / » pour la racine), pour
// le journal. Un dossier reste dans son arbre (bibliothèque ou site) et la
// racine d'un site ne bouge pas.
func deplacerDossier(ctx context.Context, d *app.Deps, id int64, parentID *int64) (nom, vers string, err error) {
	if nom, err = nomDossier(ctx, d, id); err != nil {
		return "", "", err
	}
	site, racine, err := portee(ctx, d, id)
	if err != nil {
		return "", "", err
	}
	if racine {
		return "", "", errRacine
	}
	var siteVers int64
	if parentID != nil {
		if siteVers, _, err = portee(ctx, d, *parentID); err != nil {
			return "", "", err
		}
	}
	if site != siteVers {
		return "", "", errAutreSite
	}
	vers = "/"
	if parentID != nil {
		if vers, err = nomDossier(ctx, d, *parentID); err != nil {
			return "", "", err
		}
		// Remonter depuis le parent visé : si l'on croise id, c'est un descendant.
		var n int
		err := d.DB.QueryRowContext(ctx, `WITH RECURSIVE ascendants (id, parent_id) AS (
				SELECT id, parent_id FROM dossiers WHERE id = ?
				UNION ALL
				SELECT d.id, d.parent_id FROM dossiers d JOIN ascendants a ON d.id = a.parent_id
			) SELECT COUNT(*) FROM ascendants WHERE id = ?`, *parentID, id).Scan(&n)
		if err != nil {
			return "", "", err
		}
		if n > 0 {
			return "", "", errDeplacement
		}
	}
	return nom, vers, modifier(d.DB.ExecContext(ctx, `UPDATE dossiers SET parent_id = ? WHERE id = ?`, parentID, id))
}

// errNonVide refuse la suppression d'un dossier qui contient encore
// quelque chose.
type errNonVide struct{ Fichiers, Dossiers int }

func (e errNonVide) Error() string {
	return fmt.Sprintf("bibliotheque: dossier non vide (%d fichiers, %d sous-dossiers)", e.Fichiers, e.Dossiers)
}

// supprimerDossier supprime le dossier id s'il est vide, et rend son nom
// et son parent (0 = racine). Rien n'est supprimé en cascade.
func supprimerDossier(ctx context.Context, d *app.Deps, id int64) (nom string, parent int64, err error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	var n errNonVide
	var racine bool
	err = tx.QueryRowContext(ctx, `SELECT nom, IFNULL(parent_id, 0), site_id IS NOT NULL AND parent_id IS NULL,
			(SELECT COUNT(*) FROM fichiers WHERE dossier_id = d.id),
			(SELECT COUNT(*) FROM dossiers WHERE parent_id = d.id)
		FROM dossiers d WHERE id = ?`, id).Scan(&nom, &parent, &racine, &n.Fichiers, &n.Dossiers)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, errIntrouvable
	}
	if err != nil {
		return "", 0, err
	}
	if racine {
		return "", 0, errRacine
	}
	if n.Fichiers > 0 || n.Dossiers > 0 {
		return "", 0, n
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM dossiers WHERE id = ?`, id); err != nil {
		return "", 0, err
	}
	return nom, parent, tx.Commit()
}

// modifier traduit le résultat d'un UPDATE sur une ligne.
func modifier(res sql.Result, err error) error {
	if estDoublon(err) {
		return errDoublon
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errIntrouvable
	}
	return nil
}

// Noeud est un dossier dans l'arborescence affichée.
type Noeud struct {
	ID         int64
	Parent     int64 // 0 = racine
	Nom        string
	Profondeur int
	Compte     int // fichiers du dossier et de ses sous-dossiers
	Courant    bool
	SiteID     int64 // 0 = bibliothèque
	Racine     bool  // racine de l'arbre d'un site (Nom = nom du site)
}

// Retrait rend le décalage, en pixels, du dossier dans l'arborescence.
func (n Noeud) Retrait() int { return 14 + 16*n.Profondeur }

// Niveau rend le niveau du dossier dans l'arbre (1 à 3).
func (n Noeud) Niveau() int { return min(n.Profondeur+1, 3) }

// Option rend le libellé du dossier dans un <select>, décalé selon sa profondeur.
func (n Noeud) Option() string { return strings.Repeat("   ", n.Profondeur) + n.Nom }

// arbre rend tous les dossiers en ordre de parcours (parent, puis ses
// enfants triés par nom), avec le compte de fichiers cumulé : ceux de la
// bibliothèque d'abord, puis l'arbre de chaque site, par nom de site.
//
// Seuls les dossiers visibles par u sont rendus (voir FiltreDossiers).
func arbre(ctx context.Context, d *app.Deps, u *app.Utilisateur, courant int64) ([]Noeud, error) {
	filtre, args := FiltreDossiers(u, "d")
	return arbreOu(ctx, d, filtre, args, courant)
}

// arbreOu rend l'arbre des dossiers qui vérifient filtre (alias d).
func arbreOu(ctx context.Context, d *app.Deps, filtre string, args []any, courant int64) ([]Noeud, error) {
	affiche, err := NomsAffiches(ctx, d)
	if err != nil {
		return nil, err
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT d.id, IFNULL(d.parent_id, 0), IFNULL(s.nom, ''), d.nom, IFNULL(d.site_id, 0),
		(SELECT COUNT(*) FROM fichiers f WHERE f.dossier_id = d.id), d.sensible,
		IFNULL((SELECT p.parent_id IS NULL AND p.site_id IS NOT NULL FROM dossiers p WHERE p.id = d.parent_id), 0)
		FROM dossiers d LEFT JOIN sites s ON s.id = d.site_id WHERE `+filtre, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	enfants := map[int64][]Noeud{}
	parent := map[int64]int64{}
	var tous, racines []Noeud // racines : celles des sites
	for rows.Next() {
		var n Noeud
		var site string
		var sensible, sousRacine bool
		if err := rows.Scan(&n.ID, &n.Parent, &site, &n.Nom, &n.SiteID, &n.Compte, &sensible, &sousRacine); err != nil {
			return nil, err
		}
		n.Nom = affiche(n.ID, n.Parent, n.Nom, sensible, sousRacine)
		n.Courant = n.ID == courant
		parent[n.ID] = n.Parent
		tous = append(tous, n)
		if n.SiteID != 0 && n.Parent == 0 {
			n.Racine, n.Nom = true, site
			racines = append(racines, n)
			continue
		}
		enfants[n.Parent] = append(enfants[n.Parent], n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Cumul des comptes vers les ascendants.
	cumul := map[int64]int{}
	for _, n := range tous {
		for p := n.ID; p != 0; p = parent[p] {
			cumul[p] += n.Compte
		}
	}
	var liste []Noeud
	var parcourir func(l []Noeud, prof int)
	parcourir = func(l []Noeud, prof int) {
		sort.Slice(l, func(i, j int) bool { return strings.ToLower(l[i].Nom) < strings.ToLower(l[j].Nom) })
		for _, n := range l {
			n.Profondeur, n.Compte = prof, cumul[n.ID]
			liste = append(liste, n)
			parcourir(enfants[n.ID], prof+1)
		}
	}
	parcourir(enfants[0], 0)
	parcourir(racines, 0)
	return liste, nil
}

// fil rend les dossiers de la racine jusqu'à id inclus.
func fil(liste []Noeud, id int64) []Noeud {
	par := map[int64]Noeud{}
	for _, n := range liste {
		par[n.ID] = n
	}
	var f []Noeud
	for n, ok := par[id]; ok; n, ok = par[n.Parent] {
		f = append([]Noeud{n}, f...)
	}
	return f
}

// descendants rend id et tous ses sous-dossiers, pour les écarter des
// destinations d'un déplacement.
func descendants(liste []Noeud, id int64) map[int64]bool {
	exclus := map[int64]bool{id: true}
	for _, n := range liste { // ordre de parcours : un parent précède ses enfants
		if exclus[n.Parent] {
			exclus[n.ID] = true
		}
	}
	return exclus
}
