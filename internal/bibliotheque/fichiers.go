package bibliotheque

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Types offered for a library file. The stored value stays the one from
// milestone 1; only the displayed label is translated.
var types = []string{"Image système", "Firmware", "Configuration", "Licence", "Outil", "Autre"}

// clesTypes gives the translation key of each type's label.
var clesTypes = map[string]string{
	"Image système": "library.type.system_image",
	"Firmware":      "library.type.firmware",
	"Configuration": "library.type.configuration",
	"Licence":       "library.type.license",
	"Outil":         "library.type.tool",
	"Autre":         "library.type.other",
}

// choixType is a type offered in a <select>: stored value and label key.
type choixType struct{ Valeur, Cle string }

// choixTypes returns the offered types, in order.
func choixTypes() []choixType {
	l := make([]choixType, len(types))
	for i, t := range types {
		l[i] = choixType{t, clesTypes[t]}
	}
	return l
}

var errType = errors.New("bibliotheque: type inconnu")

// Fichier is a library file as displayed.
type Fichier struct {
	ID            int64
	DossierID     int64
	Nom           string
	Taille        int64
	SHA512, MD5   string
	Type          string
	Compatibilite string
	Notes         string
	Chemin        string
	AjoutePar     string
	AjouteLe      int64
	Copie         string // name of the source the file was copied from, or ""
	// DeposeReseau: arrived over TFTP on a box, outside any hub action
	// (AjouterDepotReseau).
	DeposeReseau bool
}

// TypeLibelle returns the file's type in the given language; a type
// outside the list is returned as is.
func (f Fichier) TypeLibelle(langue string) string {
	if cle, ok := clesTypes[f.Type]; ok {
		return i18n.T(langue, cle)
	}
	return f.Type
}

// meta are the metadata entered with a file.
type meta struct {
	Type, Compatibilite, Notes string
	reseau                     bool // depose_reseau, never entered
}

func (m meta) valider() error {
	if m.Type != "" && !slices.Contains(types, m.Type) {
		return errType
	}
	return nil
}

// AjouterDepotReseau is AjouterFichier, by the hub itself, for a file
// arrived over TFTP on a box outside any hub action: marked "dropped by
// the network".
func AjouterDepotReseau(ctx context.Context, d *app.Deps, dossierID int64, nom string, r io.Reader) (int64, error) {
	return ajouter(ctx, d, dossierID, nom, r, 0, meta{reseau: true})
}

// AjouterFichier encrypts r as a stream into the library, under folder
// dossierID, and returns the file's identifier. Beyond RELAIS_MAX_UPLOAD
// bytes, nothing is added. parID 0: added by the hub itself (ajoute_par
// NULL).
func AjouterFichier(ctx context.Context, d *app.Deps, dossierID int64, nom string, r io.Reader, parID int64) (int64, error) {
	return ajouter(ctx, d, dossierID, nom, r, parID, meta{})
}

func ajouter(ctx context.Context, d *app.Deps, dossierID int64, nom string, r io.Reader, parID int64, m meta) (int64, error) {
	nom, err := nettoyerNom(nom)
	if err != nil {
		return 0, err
	}
	if err := m.valider(); err != nil {
		return 0, err
	}
	if err := dossierExiste(ctx, d, dossierID); err != nil {
		return 0, err
	}
	// Refuse a duplicate before writing a big file for nothing; the unique
	// index decides if one appears in the meantime.
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fichiers WHERE dossier_id = ? AND nom = ?`, dossierID, nom).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, errDoublon
	}

	t, err := ecrireTemporaire(d, r, d.Cfg.TailleMaxEnvoi)
	if err != nil {
		return 0, err
	}
	return enregistrer(ctx, d, t, dossierID, nom, parID, m)
}

// enregistrer inserts the row and installs the file in a single
// transaction: no row, no file in bibliotheque/, and vice versa. On
// error, the file is set aside under tmp/abandon-*.
func enregistrer(ctx context.Context, d *app.Deps, t *temporaire, dossierID int64, nom string, parID int64, m meta) (id int64, err error) {
	installe := "" // final path once the file is renamed
	defer func() {
		switch {
		case err == nil:
		case installe != "":
			abandonner(d, installe)
		default:
			abandonner(d, t.f.Name())
		}
	}()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO fichiers (dossier_id, nom, taille, sha512, md5, type, compatibilite, notes, ajoute_par, ajoute_le, depose_reseau)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), ?, ?)`,
		dossierID, nom, t.taille, t.sha512, t.md5, m.Type, m.Compatibilite, m.Notes, parID, time.Now().Unix(), m.reseau)
	if estDoublon(err) {
		return 0, errDoublon
	}
	if err != nil {
		return 0, err
	}
	id, err = res.LastInsertId()
	if err != nil {
		return 0, err
	}
	chemin := cheminFichier(id)
	if _, err := tx.ExecContext(ctx, `UPDATE fichiers SET chemin = ? WHERE id = ?`, chemin, id); err != nil {
		return 0, err
	}
	if err = t.installer(chemin); err != nil {
		return 0, err
	}
	installe = filepath.Join(d.Cfg.Donnees, chemin)
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func lireFichier(ctx context.Context, d *app.Deps, id int64) (*Fichier, error) {
	f := &Fichier{}
	err := d.DB.QueryRowContext(ctx, `SELECT f.id, f.dossier_id, f.nom, f.taille, f.sha512, f.md5, f.type, f.compatibilite, f.notes,
			f.chemin, IFNULL(u.nom, ''), IFNULL(f.ajoute_le, 0), IFNULL(so.nom, ''), f.depose_reseau
		FROM fichiers f LEFT JOIN utilisateurs u ON u.id = f.ajoute_par
		LEFT JOIN source_elements e ON e.id = f.source_element_id
		LEFT JOIN sources so ON so.id = e.source_id
		WHERE f.id = ?`, id).
		Scan(&f.ID, &f.DossierID, &f.Nom, &f.Taille, &f.SHA512, &f.MD5, &f.Type, &f.Compatibilite, &f.Notes, &f.Chemin, &f.AjoutePar, &f.AjouteLe, &f.Copie, &f.DeposeReseau)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errIntrouvable
	}
	return f, err
}

// AvecEmpreinte says whether the list shows the file's MD5: a system
// image's is compared with the value published by its vendor.
func (f Fichier) AvecEmpreinte() bool { return f.Type == typeBibliotheque("image") && f.MD5 != "" }

// avecEmpreintes says whether a file of the list shows its MD5.
func avecEmpreintes(l []Fichier) bool {
	return slices.ContainsFunc(l, Fichier.AvecEmpreinte)
}

func fichiersDuDossier(ctx context.Context, d *app.Deps, dossierID int64) ([]Fichier, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, taille, sha512, IFNULL(md5, ''), type, compatibilite, IFNULL(ajoute_le, 0), depose_reseau FROM fichiers WHERE dossier_id = ? ORDER BY nom`, dossierID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Fichier
	for rows.Next() {
		f := Fichier{DossierID: dossierID}
		if err := rows.Scan(&f.ID, &f.Nom, &f.Taille, &f.SHA512, &f.MD5, &f.Type, &f.Compatibilite, &f.AjouteLe, &f.DeposeReseau); err != nil {
			return nil, err
		}
		l = append(l, f)
	}
	return l, rows.Err()
}

func modifierMeta(ctx context.Context, d *app.Deps, id int64, m meta) error {
	if err := m.valider(); err != nil {
		return err
	}
	return modifier(d.DB.ExecContext(ctx, `UPDATE fichiers SET type = ?, compatibilite = ?, notes = ? WHERE id = ?`,
		m.Type, m.Compatibilite, m.Notes, id))
}

func deplacerFichier(ctx context.Context, d *app.Deps, id, dossierID int64) error {
	if err := dossierExiste(ctx, d, dossierID); err != nil {
		return err
	}
	return modifier(d.DB.ExecContext(ctx, `UPDATE fichiers SET dossier_id = ? WHERE id = ?`, dossierID, id))
}

// deplacerFichierVisible files file id into dossierID, if ctx's user sees
// both (errIntrouvable otherwise), and logs it. A sensitive folder touched
// requires elevation (errElevation); a sensitive file does not leave the
// sensitive folders of its site (errSortieSensible).
func deplacerFichierVisible(ctx context.Context, d *app.Deps, id, dossierID int64) error {
	u := app.UtilisateurDe(ctx)
	if err := FichierVisible(ctx, d, u, id); err != nil {
		return err
	}
	if err := DossierVisible(ctx, d, u, dossierID); err != nil {
		return err
	}
	if err := controlerDeplacementFichier(ctx, d, id, dossierID); err != nil {
		return err
	}
	f, err := lireFichier(ctx, d, id)
	if err != nil {
		return err
	}
	depuis, err := libelleDossier(ctx, d, f.DossierID)
	if err != nil {
		return err
	}
	vers, err := libelleDossier(ctx, d, dossierID)
	if err != nil {
		return err
	}
	if err := deplacerFichier(ctx, d, id, dossierID); err != nil {
		return err
	}
	return journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.file_moved", f.Nom+" : "+depuis+" → "+vers)
}

// libelleDossier returns the folder's name for the log, prefixed with the
// name of its site ("Clinique Nord › Configurations"); a site's root
// returns the site's name.
func libelleDossier(ctx context.Context, d *app.Deps, id int64) (string, error) {
	var nom, site string
	err := d.DB.QueryRowContext(ctx, `SELECT o.nom, IFNULL(s.nom, '') FROM dossiers o LEFT JOIN sites s ON s.id = o.site_id WHERE o.id = ?`, id).Scan(&nom, &site)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errIntrouvable
	}
	switch {
	case site == "":
		return nom, err
	case nom == "":
		return site, err
	}
	return site + " › " + nom, err
}

// ouvrir returns the decrypted content of the file, as a stream.
func (f *Fichier) ouvrir(d *app.Deps) (io.Reader, io.Closer, error) {
	src, err := os.Open(filepath.Join(d.Cfg.Donnees, f.Chemin))
	if err != nil {
		return nil, nil, err
	}
	clair, err := d.Cles.Lecteur(src)
	if err != nil {
		src.Close()
		return nil, nil, err
	}
	return clair, src, nil
}
