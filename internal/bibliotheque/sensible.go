package bibliotheque

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
)

// Dossiers sensibles : le dossier « Configurations » d'un site (et celui
// des configurations sans site, sous le dossier des résultats) porte
// sensible = 1. Un fichier rangé dessous, à quelque profondeur que ce
// soit, ne se télécharge ni ne s'envoie vers un boîtier sans élévation, et
// chaque accès est journalisé. Le contenu reste chiffré au repos comme
// tout fichier de la bibliothèque.

// La sensibilité ne se perd pas par un déplacement : un contenu sensible
// reste dans un dossier sensible de son site. Déplacer (ou renommer) ce
// qui touche un dossier sensible exige l'élévation ; tout déplacement est
// journalisé.
var (
	// errElevation : l'opération touche un dossier sensible, la requête
	// n'est pas sous élévation.
	errElevation = errors.New("bibliotheque: dossier sensible, élévation requise")
	// errSortieSensible : le déplacement ferait sortir un contenu sensible
	// de tout dossier sensible de son site.
	errSortieSensible = errors.New("bibliotheque: un contenu sensible reste dans un dossier sensible de son site")
)

// DossierConfigurations est le nom du dossier sensible des
// configurations sauvegardées, sous la racine d'un site et sous le dossier
// des résultats (configurations sans site). Un nom de donnée, le même dans
// toutes les langues.
const DossierConfigurations = "Configurations"

// DossierPlans est le nom du dossier des plans d'un site (plans d'étage,
// de câblage, photos), sous sa racine. Non sensible : une image s'y
// affiche sans élévation. Un nom de donnée, comme DossierConfigurations.
const DossierPlans = "Plans"

// DossierDuSite rend le dossier nom sous la racine de l'arbre du site,
// créé au premier appel ; un dossier du même nom déjà présent est repris
// tel quel. errIntrouvable si le site n'existe pas. Aucun droit n'est
// vérifié : à l'appelant de s'assurer que l'utilisateur voit le site.
func DossierDuSite(ctx context.Context, d *app.Deps, siteID int64, nom string) (int64, error) {
	nom, err := nettoyerNom(nom)
	if err != nil {
		return 0, err
	}
	racine, err := RacineSite(ctx, d, siteID)
	if err != nil {
		return 0, err
	}
	// L'index unique dossiers_nom_site rend l'insertion idempotente.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le) VALUES (?, ?, ?, ?)`,
		racine, nom, siteID, time.Now().Unix()); err != nil {
		return 0, err
	}
	var id int64
	err = d.DB.QueryRowContext(ctx, `SELECT id FROM dossiers WHERE site_id = ? AND parent_id = ? AND nom = ?`, siteID, racine, nom).Scan(&id)
	return id, err
}

// EstDoublon dit si err refuse un nom déjà pris dans le dossier.
func EstDoublon(err error) bool { return errors.Is(err, errDoublon) }

// Introuvable dit si err signale un dossier, un fichier ou un site
// inconnu.
func Introuvable(err error) bool { return errors.Is(err, errIntrouvable) }

// FichierNomme rend l'identifiant et l'empreinte SHA-512 (hex) du fichier
// nom du dossier ; errIntrouvable s'il n'y en a pas. Sert à reprendre une
// écriture interrompue sans doublon.
func FichierNomme(ctx context.Context, d *app.Deps, dossierID int64, nom string) (id int64, sha512 string, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT id, sha512 FROM fichiers WHERE dossier_id = ? AND nom = ?`, dossierID, nom).Scan(&id, &sha512)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", errIntrouvable
	}
	return id, sha512, err
}

// DossierSensibleDuSite rend le dossier nom, marqué sensible, sous la
// racine de l'arbre du site ; racine et dossier sont créés au premier
// appel, un dossier du même nom déjà présent est repris et marqué
// sensible. errIntrouvable si le site n'existe pas. Aucun droit n'est
// vérifié : à l'appelant de s'assurer que l'utilisateur voit le site.
func DossierSensibleDuSite(ctx context.Context, d *app.Deps, siteID int64, nom string) (int64, error) {
	nom, err := nettoyerNom(nom)
	if err != nil {
		return 0, err
	}
	racine, err := RacineSite(ctx, d, siteID)
	if err != nil {
		return 0, err
	}
	// L'index unique dossiers_nom_site rend l'insertion idempotente.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le, sensible) VALUES (?, ?, ?, ?, 1)`,
		racine, nom, siteID, time.Now().Unix()); err != nil {
		return 0, err
	}
	return marquerSensible(ctx, d, `SELECT id FROM dossiers WHERE site_id = ? AND parent_id = ? AND nom = ?`, siteID, racine, nom)
}

// DossierResultatsSensible rend le dossier des configurations sans site :
// DossierConfigurations, marqué sensible, sous le dossier des résultats des
// scripts (DossierResultats), créé au premier appel. Le dossier des
// résultats lui-même reste ordinaire.
func DossierResultatsSensible(ctx context.Context, d *app.Deps) (int64, error) {
	resultats, err := DossierResultats(ctx, d)
	if err != nil {
		return 0, err
	}
	nom := DossierConfigurations
	// L'index unique dossiers_nom_bibliotheque rend l'insertion idempotente.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le, sensible) VALUES (?, ?, NULL, ?, 1)`,
		resultats, nom, time.Now().Unix()); err != nil {
		return 0, err
	}
	return marquerSensible(ctx, d, `SELECT id FROM dossiers WHERE site_id IS NULL AND parent_id = ? AND nom = ?`, resultats, nom)
}

// marquerSensible lit l'identifiant du dossier rendu par q et le marque
// sensible (un dossier du même nom créé à la main ne l'était peut-être pas).
func marquerSensible(ctx context.Context, d *app.Deps, q string, args ...any) (int64, error) {
	var id int64
	if err := d.DB.QueryRowContext(ctx, q, args...).Scan(&id); err != nil {
		return 0, err
	}
	_, err := d.DB.ExecContext(ctx, `UPDATE dossiers SET sensible = 1 WHERE id = ? AND sensible = 0`, id)
	return id, err
}

// Sensible dit si le fichier est rangé dans un dossier sensible ou sous
// l'un d'eux ; errIntrouvable si le fichier n'existe pas.
func Sensible(ctx context.Context, d *app.Deps, fichierID int64) (bool, error) {
	var dossierID int64
	err := d.DB.QueryRowContext(ctx, `SELECT dossier_id FROM fichiers WHERE id = ?`, fichierID).Scan(&dossierID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errIntrouvable
	}
	if err != nil {
		return false, err
	}
	return dossierSensible(ctx, d, dossierID)
}

// dossierSensible dit si le dossier id est sensible ou sous un dossier
// sensible.
func dossierSensible(ctx context.Context, d *app.Deps, id int64) (bool, error) {
	var n sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `WITH RECURSIVE ascendants (id, parent_id, sensible) AS (
			SELECT id, parent_id, sensible FROM dossiers WHERE id = ?
			UNION ALL
			SELECT d.id, d.parent_id, d.sensible FROM dossiers d JOIN ascendants a ON d.id = a.parent_id
		) SELECT MAX(sensible) FROM ascendants`, id).Scan(&n)
	if err != nil {
		return false, err
	}
	if !n.Valid {
		return false, errIntrouvable
	}
	return n.Int64 != 0, nil
}

// exigerElevationSi rend errElevation si sensible et que ctx n'est pas
// sous élévation.
func exigerElevationSi(ctx context.Context, sensible bool) error {
	if sensible && !auth.Eleve(ctx) {
		return errElevation
	}
	return nil
}

// controlerDeplacementFichier vérifie que le fichier id peut aller dans
// dossierID : élévation si l'un ou l'autre dossier est sensible ou si le
// fichier change d'arbre (site, bibliothèque) ; un
// fichier sensible ne va que dans un dossier sensible de son site.
func controlerDeplacementFichier(ctx context.Context, d *app.Deps, id, dossierID int64) error {
	var depuis int64
	if err := d.DB.QueryRowContext(ctx, `SELECT dossier_id FROM fichiers WHERE id = ?`, id).Scan(&depuis); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errIntrouvable
		}
		return err
	}
	avant, err := dossierSensible(ctx, d, depuis)
	if err != nil {
		return err
	}
	apres, err := dossierSensible(ctx, d, dossierID)
	if err != nil {
		return err
	}
	siteAvant, _, err := portee(ctx, d, depuis)
	if err != nil {
		return err
	}
	siteApres, _, err := portee(ctx, d, dossierID)
	if err != nil {
		return err
	}
	// Changer d'arbre (site ↔ bibliothèque, ou d'un site à l'autre)
	// exige aussi l'élévation.
	if err := exigerElevationSi(ctx, avant || apres || siteAvant != siteApres); err != nil {
		return err
	}
	if !avant {
		return nil
	}
	if !apres || siteAvant != siteApres {
		return errSortieSensible
	}
	return nil
}

// controlerDeplacementDossier vérifie que le dossier id peut aller sous
// parentID (nil = racine) : élévation s'il est sensible, s'il contient un
// dossier sensible ou si la destination l'est ; un dossier qui n'est
// sensible que par un ascendant ne sort pas de tout dossier sensible (un
// dossier ne change pas de site : deplacerDossier le refuse).
func controlerDeplacementDossier(ctx context.Context, d *app.Deps, id int64, parentID *int64) error {
	avant, err := dossierSensible(ctx, d, id)
	if err != nil {
		return err
	}
	apres := false
	if parentID != nil {
		if apres, err = dossierSensible(ctx, d, *parentID); err != nil {
			return err
		}
	}
	var propre, contenu bool
	err = d.DB.QueryRowContext(ctx, `WITH RECURSIVE descendants (id, sensible) AS (
			SELECT id, sensible FROM dossiers WHERE id = ?
			UNION ALL
			SELECT d.id, d.sensible FROM dossiers d JOIN descendants x ON d.parent_id = x.id
		) SELECT (SELECT sensible FROM dossiers WHERE id = ?) = 1, IFNULL(MAX(sensible), 0) = 1 FROM descendants`, id, id).Scan(&propre, &contenu)
	if err != nil {
		return err
	}
	if err := exigerElevationSi(ctx, avant || apres || contenu); err != nil {
		return err
	}
	if avant && !propre && !apres {
		return errSortieSensible
	}
	return nil
}
