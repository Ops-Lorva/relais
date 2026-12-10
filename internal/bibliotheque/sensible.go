package bibliotheque

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
)

// Sensitive folders: a site's "Configurations" folder (and that of the
// configurations without a site, under the results folder) carries
// sensible = 1. A file filed below it, at whatever depth, is neither
// downloaded nor sent to a box without elevation, and each access is
// logged. The content stays encrypted at rest like any library file.

// Sensitivity is not lost through a move: a sensitive content stays in a
// sensitive folder of its site. Moving (or renaming) what touches a
// sensitive folder requires elevation; every move is logged.
var (
	// errElevation: the operation touches a sensitive folder, the request is
	// not under elevation.
	errElevation = errors.New("bibliotheque: dossier sensible, élévation requise")
	// errSortieSensible: the move would take a sensitive content out of
	// every sensitive folder of its site.
	errSortieSensible = errors.New("bibliotheque: un contenu sensible reste dans un dossier sensible de son site")
)

// DossierConfigurations is the name of the sensitive folder of the saved
// configurations, under a site's root and under the results folder
// (configurations without a site). A data name, the same in every
// language.
const DossierConfigurations = "Configurations"

// DossierPlans is the name of a site's plans folder (floor plans, cabling
// plans, photos), under its root. Not sensitive: an image displays there
// without elevation. A data name, like DossierConfigurations.
const DossierPlans = "Plans"

// DossierDuSite returns folder nom under the root of the site's tree,
// created on the first call; a folder of the same name already present is
// taken over as is. errIntrouvable if the site does not exist. No right
// is checked: up to the caller to make sure the user sees the site.
func DossierDuSite(ctx context.Context, d *app.Deps, siteID int64, nom string) (int64, error) {
	nom, err := nettoyerNom(nom)
	if err != nil {
		return 0, err
	}
	racine, err := RacineSite(ctx, d, siteID)
	if err != nil {
		return 0, err
	}
	// The unique index dossiers_nom_site makes the insert idempotent.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le) VALUES (?, ?, ?, ?)`,
		racine, nom, siteID, time.Now().Unix()); err != nil {
		return 0, err
	}
	var id int64
	err = d.DB.QueryRowContext(ctx, `SELECT id FROM dossiers WHERE site_id = ? AND parent_id = ? AND nom = ?`, siteID, racine, nom).Scan(&id)
	return id, err
}

// EstDoublon says whether err refuses a name already taken in the folder.
func EstDoublon(err error) bool { return errors.Is(err, errDoublon) }

// IsInvalidName says whether err refuses a file or folder name.
func IsInvalidName(err error) bool { return errors.Is(err, errNom) }

// Introuvable says whether err signals an unknown folder, file or site.
func Introuvable(err error) bool { return errors.Is(err, errIntrouvable) }

// FichierNomme returns the identifier and the SHA-512 hash (hex) of file
// nom of the folder; errIntrouvable if there is none. Serves to resume an
// interrupted write without a duplicate.
func FichierNomme(ctx context.Context, d *app.Deps, dossierID int64, nom string) (id int64, sha512 string, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT id, sha512 FROM fichiers WHERE dossier_id = ? AND nom = ?`, dossierID, nom).Scan(&id, &sha512)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", errIntrouvable
	}
	return id, sha512, err
}

// DossierSensibleDuSite returns folder nom, marked sensitive, under the
// root of the site's tree; root and folder are created on the first call,
// a folder of the same name already present is taken over and marked
// sensitive. errIntrouvable if the site does not exist. No right is
// checked: up to the caller to make sure the user sees the site.
func DossierSensibleDuSite(ctx context.Context, d *app.Deps, siteID int64, nom string) (int64, error) {
	nom, err := nettoyerNom(nom)
	if err != nil {
		return 0, err
	}
	racine, err := RacineSite(ctx, d, siteID)
	if err != nil {
		return 0, err
	}
	// The unique index dossiers_nom_site makes the insert idempotent.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le, sensible) VALUES (?, ?, ?, ?, 1)`,
		racine, nom, siteID, time.Now().Unix()); err != nil {
		return 0, err
	}
	return marquerSensible(ctx, d, `SELECT id FROM dossiers WHERE site_id = ? AND parent_id = ? AND nom = ?`, siteID, racine, nom)
}

// DossierResultatsSensible returns the folder of the configurations
// without a site: DossierConfigurations, marked sensitive, under the
// scripts' results folder (DossierResultats), created on the first call.
// The results folder itself stays ordinary.
func DossierResultatsSensible(ctx context.Context, d *app.Deps) (int64, error) {
	resultats, err := DossierResultats(ctx, d)
	if err != nil {
		return 0, err
	}
	nom := DossierConfigurations
	// The unique index dossiers_nom_bibliotheque makes the insert idempotent.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le, sensible) VALUES (?, ?, NULL, ?, 1)`,
		resultats, nom, time.Now().Unix()); err != nil {
		return 0, err
	}
	return marquerSensible(ctx, d, `SELECT id FROM dossiers WHERE site_id IS NULL AND parent_id = ? AND nom = ?`, resultats, nom)
}

// marquerSensible reads the identifier of the folder returned by q and
// marks it sensitive (a folder of the same name created by hand perhaps
// was not).
func marquerSensible(ctx context.Context, d *app.Deps, q string, args ...any) (int64, error) {
	var id int64
	if err := d.DB.QueryRowContext(ctx, q, args...).Scan(&id); err != nil {
		return 0, err
	}
	_, err := d.DB.ExecContext(ctx, `UPDATE dossiers SET sensible = 1 WHERE id = ? AND sensible = 0`, id)
	return id, err
}

// Sensible says whether the file is filed in a sensitive folder or under
// one of them; errIntrouvable if the file does not exist.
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

// dossierSensible says whether folder id is sensitive or under a
// sensitive folder.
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

// exigerElevationSi returns errElevation if sensible and ctx is not under
// elevation.
func exigerElevationSi(ctx context.Context, sensible bool) error {
	if sensible && !auth.Eleve(ctx) {
		return errElevation
	}
	return nil
}

// controlerDeplacementFichier checks that file id can go into dossierID:
// elevation if either folder is sensitive or if the file changes tree
// (site, library); a sensitive file only goes into a sensitive folder of
// its site.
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
	// Changing tree (site ↔ library, or from one site to another) also
	// requires elevation.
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

// controlerDeplacementDossier checks that folder id can go under parentID
// (nil = root): elevation if it is sensitive, if it contains a sensitive
// folder or if the destination is; a folder that is only sensitive
// through an ancestor does not leave every sensitive folder (a folder
// does not change site: deplacerDossier refuses it).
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
