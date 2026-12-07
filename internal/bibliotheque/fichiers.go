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

// Types proposés pour un fichier de la bibliothèque. La valeur stockée
// reste celle du jalon 1 ; seul le libellé affiché est traduit.
var types = []string{"Image système", "Firmware", "Configuration", "Licence", "Outil", "Autre"}

// clesTypes donne la clé de traduction du libellé de chaque type.
var clesTypes = map[string]string{
	"Image système": "library.type.system_image",
	"Firmware":      "library.type.firmware",
	"Configuration": "library.type.configuration",
	"Licence":       "library.type.license",
	"Outil":         "library.type.tool",
	"Autre":         "library.type.other",
}

// choixType est un type proposé dans un <select> : valeur stockée et clé
// du libellé.
type choixType struct{ Valeur, Cle string }

// choixTypes rend les types proposés, dans l'ordre.
func choixTypes() []choixType {
	l := make([]choixType, len(types))
	for i, t := range types {
		l[i] = choixType{t, clesTypes[t]}
	}
	return l
}

var errType = errors.New("bibliotheque: type inconnu")

// Fichier est un fichier de la bibliothèque tel qu'affiché.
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
	Copie         string // nom de la source d'où le fichier a été copié, ou ""
	// DeposeReseau : arrivé par TFTP sur un boîtier, hors de toute action
	// du hub (AjouterDepotReseau).
	DeposeReseau bool
}

// TypeLibelle rend le type du fichier dans la langue donnée ; un type
// hors liste est rendu tel quel.
func (f Fichier) TypeLibelle(langue string) string {
	if cle, ok := clesTypes[f.Type]; ok {
		return i18n.T(langue, cle)
	}
	return f.Type
}

// meta sont les métadonnées saisies avec un fichier.
type meta struct {
	Type, Compatibilite, Notes string
	reseau                     bool // depose_reseau, jamais saisi
}

func (m meta) valider() error {
	if m.Type != "" && !slices.Contains(types, m.Type) {
		return errType
	}
	return nil
}

// AjouterDepotReseau est AjouterFichier, par le hub lui-même, pour un
// fichier arrivé par TFTP sur un boîtier hors de toute action du hub :
// marqué « déposé par le réseau ».
func AjouterDepotReseau(ctx context.Context, d *app.Deps, dossierID int64, nom string, r io.Reader) (int64, error) {
	return ajouter(ctx, d, dossierID, nom, r, 0, meta{reseau: true})
}

// AjouterFichier chiffre r en flux dans la bibliothèque, sous le dossier
// dossierID, et rend l'identifiant du fichier. Au-delà de RELAIS_MAX_UPLOAD
// octets, rien n'est ajouté. parID 0 : ajouté par le hub lui-même
// (ajoute_par NULL).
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
	// Refuser un doublon avant d'écrire un gros fichier pour rien ; l'index
	// unique tranche s'il en apparaît un entre-temps.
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

// enregistrer insère la ligne et installe le fichier dans une même
// transaction : sans ligne, pas de fichier dans bibliotheque/, et l'inverse.
// En cas d'erreur, le fichier est mis de côté sous tmp/abandon-*.
func enregistrer(ctx context.Context, d *app.Deps, t *temporaire, dossierID int64, nom string, parID int64, m meta) (id int64, err error) {
	installe := "" // chemin définitif une fois le fichier renommé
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

// AvecEmpreinte dit si la liste montre le MD5 du fichier : celui d'une
// image système se compare à la valeur publiée par son éditeur.
func (f Fichier) AvecEmpreinte() bool { return f.Type == typeBibliotheque("image") && f.MD5 != "" }

// avecEmpreintes dit si un fichier de la liste montre son MD5.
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

// deplacerFichierVisible range le fichier id dans dossierID, si
// l'utilisateur de ctx voit l'un et l'autre (errIntrouvable sinon), et
// l'inscrit au journal. Un dossier sensible touché exige l'élévation
// (errElevation) ; un fichier sensible ne quitte pas les dossiers
// sensibles de son site (errSortieSensible).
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

// libelleDossier rend le nom du dossier pour le journal, préfixé du nom
// de son site (« Clinique Nord › Configurations ») ; la racine d'un site
// rend le nom du site.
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

// ouvrir rend le contenu déchiffré du fichier, en flux.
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
