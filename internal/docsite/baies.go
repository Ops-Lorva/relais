package docsite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

const (
	// HauteurMax is the greatest height of a rack, in units.
	HauteurMax = 60
	// SerieMax is the largest number of racks created at once.
	SerieMax = 100
	// PhotoMax is the largest size of a rack photo.
	PhotoMax = 20 << 20
	// dossierPhotos: under RELAIS_DATA_DIR, one folder per site.
	dossierPhotos = "baies"
)

// ErrPhoto: photo refused (neither JPEG, PNG nor WebP, or too big).
var ErrPhoto = ErrSaisie{"sitedoc.error.photo"}

// Baie is a documented rack of a site. Occupes, Equipements: read-only
// (occupied units, reserved spaces included, placed devices).
type Baie struct {
	ID, SiteID           int64
	Nom                  string
	Hauteur              int
	Emplacement, Note    string
	Occupes, Equipements int
}

// Pct returns the share of occupied units, in percent.
func (b Baie) Pct() float64 {
	if b.Hauteur == 0 {
		return 0
	}
	return float64(b.Occupes) * 100 / float64(b.Hauteur)
}

// Charge returns the rounded occupancy rate, in percent.
func (b Baie) Charge() int { return int(b.Pct() + 0.5) }

const selectionBaies = `SELECT b.id, b.site_id, b.nom, b.hauteur, b.emplacement, b.note,
	(SELECT IFNULL(SUM(e.hauteur_u), 0) FROM site_equipements e WHERE e.baie_id = b.id AND e.retire_le IS NULL)
		+ (SELECT IFNULL(SUM(x.hauteur_u), 0) FROM site_baie_reserves x WHERE x.baie_id = b.id AND x.retire_le IS NULL),
	(SELECT COUNT(*) FROM site_equipements e WHERE e.baie_id = b.id AND e.retire_le IS NULL)
	FROM site_baies b WHERE b.retire_le IS NULL AND b.site_id = ?`

func scannerBaie(rows interface{ Scan(...any) error }) (Baie, error) {
	var b Baie
	err := rows.Scan(&b.ID, &b.SiteID, &b.Nom, &b.Hauteur, &b.Emplacement, &b.Note, &b.Occupes, &b.Equipements)
	return b, err
}

// Baies returns the site's racks, by name.
func Baies(ctx context.Context, d *app.Deps, siteID int64) ([]Baie, error) {
	rows, err := d.DB.QueryContext(ctx, selectionBaies+` ORDER BY b.nom COLLATE NOCASE, b.id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Baie
	for rows.Next() {
		b, err := scannerBaie(rows)
		if err != nil {
			return nil, err
		}
		l = append(l, b)
	}
	return l, rows.Err()
}

func lireBaie(ctx context.Context, d *app.Deps, siteID, id int64) (Baie, error) {
	b, err := scannerBaie(d.DB.QueryRowContext(ctx, selectionBaies+` AND b.id = ?`, siteID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrIntrouvable
	}
	return b, err
}

// nomPris says whether another rack of the site already has this name.
func nomPris(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, siteID, sauf int64, nom string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM site_baies WHERE site_id = ? AND id != ? AND retire_le IS NULL AND nom = ? COLLATE NOCASE`, siteID, sauf, nom).Scan(&n)
	return n > 0, err
}

func (b *Baie) nettoyer() error {
	b.Nom, b.Emplacement, b.Note = strings.TrimSpace(b.Nom), strings.TrimSpace(b.Emplacement), strings.TrimSpace(b.Note)
	if b.Nom == "" {
		return ErrSaisie{"sitedoc.error.name"}
	}
	if b.Hauteur < 1 || b.Hauteur > HauteurMax {
		return ErrSaisie{"sitedoc.error.height"}
	}
	return nil
}

// ecrireBaie creates (zero ID) or modifies rack b; returns its id. A rack
// cannot be shrunk below its highest device or reserved space.
func ecrireBaie(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie) (int64, error) {
	if err := b.nettoyer(); err != nil {
		return 0, err
	}
	if pris, err := nomPris(ctx, d.DB, s.ID, b.ID, b.Nom); err != nil {
		return 0, err
	} else if pris {
		return 0, ErrSaisie{"sitedoc.error.rack_exists"}
	}
	maintenant := time.Now().Unix()
	if b.ID == 0 {
		res, err := d.DB.ExecContext(ctx, `INSERT INTO site_baies (site_id, nom, hauteur, emplacement, note, cree_le, modifie_le) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			s.ID, b.Nom, b.Hauteur, b.Emplacement, b.Note, maintenant, maintenant)
		if err != nil {
			return 0, err
		}
		noter(ctx, d, u, "journal.site_rack_created", b.Nom, s)
		return res.LastInsertId()
	}
	var haut int
	if err := d.DB.QueryRowContext(ctx, `SELECT MAX(
		(SELECT IFNULL(MAX(position_u + hauteur_u - 1), 0) FROM site_equipements WHERE baie_id = ? AND retire_le IS NULL),
		(SELECT IFNULL(MAX(position_u + hauteur_u - 1), 0) FROM site_baie_reserves WHERE baie_id = ? AND retire_le IS NULL))`, b.ID, b.ID).Scan(&haut); err != nil {
		return 0, err
	}
	if b.Hauteur < haut {
		return 0, ErrSaisie{"sitedoc.error.height_used"}
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE site_baies SET nom = ?, hauteur = ?, emplacement = ?, note = ?, modifie_le = ? WHERE id = ? AND site_id = ? AND retire_le IS NULL`,
		b.Nom, b.Hauteur, b.Emplacement, b.Note, maintenant, b.ID, s.ID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrIntrouvable
	}
	noter(ctx, d, u, "journal.site_rack_updated", b.Nom, s)
	return b.ID, nil
}

// Serie describes racks to create at once: Nombre racks of Hauteur
// units, named Prefixe followed by a number starting at Premier.
type Serie struct {
	Prefixe         string
	Premier, Nombre int
	Hauteur         int
	Emplacement     string
}

// Noms returns the names of the series' racks: the number is padded with
// zeros to the width of the last one, two digits at least.
func (x Serie) Noms() []string {
	largeur := max(2, len(strconv.Itoa(x.Premier+x.Nombre-1)))
	l := make([]string, x.Nombre)
	for k := range l {
		l[k] = fmt.Sprintf("%s%0*d", x.Prefixe, largeur, x.Premier+k)
	}
	return l
}

// creerSerie creates the racks of the series, all or none.
func creerSerie(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, x Serie) error {
	x.Prefixe, x.Emplacement = strings.TrimSpace(x.Prefixe), strings.TrimSpace(x.Emplacement)
	if x.Nombre < 1 || x.Nombre > SerieMax {
		return ErrSaisie{"sitedoc.error.batch_count"}
	}
	if x.Premier < 0 {
		return ErrSaisie{"sitedoc.error.batch_first"}
	}
	if x.Hauteur < 1 || x.Hauteur > HauteurMax {
		return ErrSaisie{"sitedoc.error.height"}
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	noms := x.Noms()
	for _, nom := range noms {
		if pris, err := nomPris(ctx, tx, s.ID, 0, nom); err != nil {
			return err
		} else if pris {
			return ErrSaisie{"sitedoc.error.rack_exists"}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO site_baies (site_id, nom, hauteur, emplacement, cree_le, modifie_le) VALUES (?, ?, ?, ?, ?, ?)`,
			s.ID, nom, x.Hauteur, x.Emplacement, maintenant, maintenant); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_racks_created", noms[0]+" … "+noms[len(noms)-1], s)
	return nil
}

// retirerBaie removes the rack (retire_le); its devices remain, outside
// any rack.
func retirerBaie(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, id int64) error {
	b, err := lireBaie(ctx, d, s.ID, id)
	if err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE site_baies SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_equipements SET baie_id = NULL, position_u = NULL WHERE baie_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_baie_reserves SET retire_le = ? WHERE baie_id = ? AND retire_le IS NULL`, time.Now().Unix(), id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_rack_retired", b.Nom, s)
	return nil
}

// placer puts the site's device into rack b, from unit position (the
// bottom one) over hauteur units. The space must be free.
func placer(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, equipementID int64, position, hauteur int) error {
	e, err := lireEquipement(ctx, d, s.ID, equipementID)
	if err != nil {
		return ErrSaisie{"sitedoc.error.place_equipment"}
	}
	if hauteur < 1 || position < 1 || position+hauteur-1 > b.Hauteur {
		return ErrSaisie{"sitedoc.error.place"}
	}
	if pris, err := placePrise(ctx, d, b.ID, e.ID, 0, position, hauteur); err != nil {
		return err
	} else if pris {
		return ErrSaisie{"sitedoc.error.place_taken"}
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_equipements SET baie_id = ?, position_u = ?, hauteur_u = ?, modifie_le = ? WHERE id = ?`,
		b.ID, position, hauteur, time.Now().Unix(), e.ID); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_rack_placed", e.Nom+" › "+b.Nom+" U"+strconv.Itoa(position), s)
	return nil
}

// placePrise says whether units position to position+hauteur-1 of the
// rack touch a placed device (other than sauf) or a reserved space
// (other than saufReserve).
func placePrise(ctx context.Context, d *app.Deps, baieID, sauf, saufReserve int64, position, hauteur int) (bool, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM site_equipements WHERE baie_id = ? AND id != ? AND retire_le IS NULL
			AND position_u <= ? AND position_u + hauteur_u - 1 >= ?)
		+ (SELECT COUNT(*) FROM site_baie_reserves WHERE baie_id = ? AND id != ? AND retire_le IS NULL
			AND position_u <= ? AND position_u + hauteur_u - 1 >= ?)`,
		baieID, sauf, position+hauteur-1, position, baieID, saufReserve, position+hauteur-1, position).Scan(&n)
	return n > 0, err
}

// Reserve is a reserved space of a rack: units taken by something other
// than the site's devices.
type Reserve struct {
	ID                  int64
	Libelle             string
	PositionU, HauteurU int
}

// Reserves returns the rack's reserved spaces, from highest to lowest.
func Reserves(ctx context.Context, d *app.Deps, baieID int64) ([]Reserve, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, libelle, position_u, hauteur_u FROM site_baie_reserves WHERE baie_id = ? AND retire_le IS NULL ORDER BY position_u DESC`, baieID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Reserve
	for rows.Next() {
		var x Reserve
		if err := rows.Scan(&x.ID, &x.Libelle, &x.PositionU, &x.HauteurU); err != nil {
			return nil, err
		}
		l = append(l, x)
	}
	return l, rows.Err()
}

// reserverEspace keeps, in rack b, hauteur units starting at unit
// position (the bottom one) under the given label. The space must be free.
func reserverEspace(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, libelle string, position, hauteur int) error {
	libelle = strings.TrimSpace(libelle)
	if libelle == "" || len(libelle) > 80 {
		return ErrSaisie{"sitedoc.error.reserve_label"}
	}
	if hauteur < 1 || position < 1 || position+hauteur-1 > b.Hauteur {
		return ErrSaisie{"sitedoc.error.place"}
	}
	if pris, err := placePrise(ctx, d, b.ID, 0, 0, position, hauteur); err != nil {
		return err
	} else if pris {
		return ErrSaisie{"sitedoc.error.place_taken"}
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO site_baie_reserves (baie_id, libelle, position_u, hauteur_u, cree_le) VALUES (?, ?, ?, ?, ?)`,
		b.ID, libelle, position, hauteur, time.Now().Unix()); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_rack_reserved", libelle+" › "+b.Nom+" U"+strconv.Itoa(position), s)
	return nil
}

// creerDansBaie creates device e (name and type) and places it in rack
// b; nothing is created if the space does not fit.
func creerDansBaie(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, e Equipement, position, hauteur int) error {
	if hauteur < 1 || position < 1 || position+hauteur-1 > b.Hauteur {
		return ErrSaisie{"sitedoc.error.place"}
	}
	if pris, err := placePrise(ctx, d, b.ID, 0, 0, position, hauteur); err != nil {
		return err
	} else if pris {
		return ErrSaisie{"sitedoc.error.place_taken"}
	}
	id, err := ecrireEquipement(ctx, d, u, s, e)
	if err != nil {
		return err
	}
	return placer(ctx, d, u, s, b, id, position, hauteur)
}

// deplacer moves to unit position (the bottom one) an element already in
// rack b, without changing its height: device id, or reserved space id if
// reserve.
func deplacer(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, reserve bool, id int64, position int) error {
	if !reserve {
		e, err := lireEquipement(ctx, d, s.ID, id)
		if err != nil || e.BaieID != b.ID {
			return ErrIntrouvable
		}
		return placer(ctx, d, u, s, b, id, position, e.HauteurU)
	}
	var libelle string
	var hauteur int
	if err := d.DB.QueryRowContext(ctx, `SELECT libelle, hauteur_u FROM site_baie_reserves WHERE id = ? AND baie_id = ? AND retire_le IS NULL`, id, b.ID).Scan(&libelle, &hauteur); err != nil {
		return ErrIntrouvable
	}
	if position < 1 || position+hauteur-1 > b.Hauteur {
		return ErrSaisie{"sitedoc.error.place"}
	}
	if pris, err := placePrise(ctx, d, b.ID, 0, id, position, hauteur); err != nil {
		return err
	} else if pris {
		return ErrSaisie{"sitedoc.error.place_taken"}
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_baie_reserves SET position_u = ? WHERE id = ?`, position, id); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_rack_reserved", libelle+" › "+b.Nom+" U"+strconv.Itoa(position), s)
	return nil
}

// libererEspace removes reserved space id from rack b (retire_le).
func libererEspace(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, id int64) error {
	var libelle string
	if err := d.DB.QueryRowContext(ctx, `SELECT libelle FROM site_baie_reserves WHERE id = ? AND baie_id = ? AND retire_le IS NULL`, id, b.ID).Scan(&libelle); err != nil {
		return ErrIntrouvable
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_baie_reserves SET retire_le = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_rack_released", libelle+" › "+b.Nom, s)
	return nil
}

// sortir removes the device from rack b.
func sortir(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, equipementID int64) error {
	e, err := lireEquipement(ctx, d, s.ID, equipementID)
	if err != nil || e.BaieID != b.ID {
		return ErrIntrouvable
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_equipements SET baie_id = NULL, position_u = NULL, modifie_le = ? WHERE id = ?`, time.Now().Unix(), e.ID); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_rack_unplaced", e.Nom+" › "+b.Nom, s)
	return nil
}

// Photo is a photo of a rack.
type Photo struct {
	ID     int64
	Type   string
	Taille int64
	chemin string
}

// Photos returns the rack's photos, from oldest to most recent.
func Photos(ctx context.Context, d *app.Deps, baieID int64) ([]Photo, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, type, taille, chemin FROM site_baie_photos WHERE baie_id = ? AND retire_le IS NULL ORDER BY id`, baieID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Photo
	for rows.Next() {
		var p Photo
		if err := rows.Scan(&p.ID, &p.Type, &p.Taille, &p.chemin); err != nil {
			return nil, err
		}
		l = append(l, p)
	}
	return l, rows.Err()
}

// ajouterPhoto encrypts the photo on disk and registers it with the
// rack. Only JPEG, PNG and WebP are accepted, recognised by their content.
func ajouterPhoto(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, src io.Reader) error {
	tete := make([]byte, 512)
	n, err := io.ReadFull(src, tete)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	tete = tete[:n]
	typ := http.DetectContentType(tete)
	if typ != "image/jpeg" && typ != "image/png" && typ != "image/webp" {
		return ErrPhoto
	}
	dossier := dossierPhotos + "/" + strconv.FormatInt(s.ID, 10)
	if err := os.MkdirAll(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(dossier)), 0o700); err != nil {
		return err
	}
	var hasard [12]byte
	rand.Read(hasard[:])
	chemin := dossier + "/" + hex.EncodeToString(hasard[:]) + ".rlv"
	complet := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	f, err := os.OpenFile(complet, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	var taille int64
	cw, err := d.Cles.Ecrivain(f)
	if err == nil {
		taille, err = io.Copy(cw, io.LimitReader(io.MultiReader(strings.NewReader(string(tete)), src), PhotoMax+1))
		if err == nil && taille > PhotoMax {
			err = ErrPhoto
		}
		if errc := cw.Close(); err == nil {
			err = errc
		}
	}
	if errc := f.Close(); err == nil {
		err = errc
	}
	if err == nil {
		_, err = d.DB.ExecContext(ctx, `INSERT INTO site_baie_photos (baie_id, chemin, type, taille, cree_le) VALUES (?, ?, ?, ?, ?)`, b.ID, chemin, typ, taille, time.Now().Unix())
	}
	if err != nil {
		// Never deleted: set aside, out of every list.
		os.Rename(complet, complet+".echec")
		return err
	}
	noter(ctx, d, u, "journal.site_rack_photo_added", b.Nom, s)
	return nil
}

// ouvrirPhoto returns photo id of the rack, in clear.
func ouvrirPhoto(ctx context.Context, d *app.Deps, baieID, id int64) (Photo, io.ReadCloser, error) {
	var p Photo
	err := d.DB.QueryRowContext(ctx, `SELECT id, type, taille, chemin FROM site_baie_photos WHERE id = ? AND baie_id = ? AND retire_le IS NULL`, id, baieID).Scan(&p.ID, &p.Type, &p.Taille, &p.chemin)
	if err != nil {
		return p, nil, ErrIntrouvable
	}
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(p.chemin)))
	if err != nil {
		return p, nil, err
	}
	clair, err := d.Cles.Lecteur(f)
	if err != nil {
		f.Close()
		return p, nil, err
	}
	return p, struct {
		io.Reader
		io.Closer
	}{clair, f}, nil
}

// retirerPhoto removes the photo from the rack (retire_le); the file stays.
func retirerPhoto(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, b Baie, id int64) error {
	res, err := d.DB.ExecContext(ctx, `UPDATE site_baie_photos SET retire_le = ? WHERE id = ? AND baie_id = ? AND retire_le IS NULL`, time.Now().Unix(), id, b.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrIntrouvable
	}
	noter(ctx, d, u, "journal.site_rack_photo_retired", b.Nom, s)
	return nil
}
