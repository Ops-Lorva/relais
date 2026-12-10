package scripts

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// The manifest lives in internal/manifeste, a pure package shared with the
// agent; these aliases keep the names known to the hub.
type (
	Manifeste = manifeste.Manifeste
	Parametre = manifeste.Parametre
	Textes    = manifeste.Textes
)

// LireManifeste reads and validates a relais.yaml (manifeste.Lire).
func LireManifeste(b []byte) (Manifeste, error) { return manifeste.Lire(b) }

// TailleMaxArchive is the maximum size of an imported .zip.
const TailleMaxArchive = 20 << 20

// Bounds of an archive, against decompression bombs. Variables for the
// tests.
var (
	maxEntrees           = 1000
	maxDecompresse int64 = 100 << 20
	maxManifeste   int64 = 256 << 10
)

// slugMax is the maximum length of a script identifier (pattern of the
// boxes' store).
const slugMax = 64

// versionDefaut is the version of a script whose manifest gives none.
const versionDefaut = "0.1.0"

// ErrExiste signals a script already imported in the same version.
var ErrExiste = errors.New("ce script existe déjà dans cette version")

// ErrArchive signals a refused archive; its message, in French, is
// translated at display (Erreurs).
type ErrArchive struct{ Err error }

func (e *ErrArchive) Error() string { return e.Err.Error() }
func (e *ErrArchive) Unwrap() error { return e.Err }

func refus(format string, a ...any) error {
	return &ErrArchive{fmt.Errorf(format, a...)}
}

// Importer validates a script .zip archive, stores it encrypted in
// <Donnees>/scripts/<id>.zip.rlv and creates the script in draft state.
// parID is the importing user (0 = system). Returns ErrExiste if the same
// slug exists in the same version, *ErrArchive if the archive is refused.
func Importer(ctx context.Context, d *app.Deps, archive io.ReaderAt, taille int64, parID int64) (int64, error) {
	return importerDe(ctx, d, archive, taille, parID, provenance{})
}

// provenance is the source element a copy comes from; the zero value is
// an import.
type provenance struct {
	ElementID       int64
	Source, Dossier string
}

func importerDe(ctx context.Context, d *app.Deps, archive io.ReaderAt, taille int64, parID int64, p provenance) (int64, error) {
	if taille > TailleMaxArchive {
		return 0, refus("archive de plus de %d Mio", TailleMaxArchive>>20)
	}
	z, err := zip.NewReader(archive, taille)
	if err != nil {
		return 0, refus("archive .zip illisible")
	}
	racine, brut, err := verifier(z)
	if err != nil {
		return 0, err
	}
	m, err := LireManifeste(brut)
	if err == nil {
		err = m.RolesRetires()
	}
	if err != nil {
		return 0, &ErrArchive{err}
	}
	if !contient(z, path.Join(racine, m.Executable)) {
		return 0, refus("executable : %s absent de l'archive", m.Executable)
	}
	slug := normaliser(path.Base(racine))
	if racine == "" || slug == "" {
		slug = normaliser(m.Nom)
	}
	if slug == "" {
		return 0, refus("nom : aucun identifiant n'en est tiré")
	}
	// The boxes refuse an identifier of more than 64 characters: refuse it
	// here rather than at signing.
	if len(slug) > slugMax {
		return 0, refus("nom : identifiant %q de plus de %d caractères", slug, slugMax)
	}
	version := strings.TrimSpace(m.Version)
	if version == "" {
		version = versionDefaut
	}

	var parNom string
	var acteurID *int64
	if parID != 0 {
		acteurID = &parID
		if err := d.DB.QueryRowContext(ctx, `SELECT nom FROM utilisateurs WHERE id = ?`, parID).Scan(&parNom); err != nil {
			return 0, err
		}
	} else {
		parNom = "système"
	}

	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var existe int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scripts WHERE slug = ? AND version = ?`, slug, version).Scan(&existe); err != nil {
		return 0, err
	}
	if existe > 0 {
		return 0, ErrExiste
	}
	origine, action, detail := "import", "scripts.audit.imported", m.Nom+" "+version
	var elementID *int64
	if p.ElementID != 0 {
		origine, action, detail = "source", "scripts.audit.copied", detail+" · "+p.Source
		elementID = &p.ElementID
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO scripts (slug, nom, version, public, besoin, manifeste, etat, importe_par, importe_le, dossier, origine, source_element_id)
		 VALUES (?, ?, ?, ?, ?, ?, 'brouillon', ?, ?, ?, ?, ?)`,
		slug, m.Nom, version, m.Public, strings.Join(m.Besoin, ","), string(brut), acteurID, time.Now().Unix(),
		p.Dossier, origine, elementID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrExiste
		}
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	chemin := filepath.Join("scripts", strconv.FormatInt(id, 10)+".zip.rlv")
	if _, err := tx.ExecContext(ctx, `UPDATE scripts SET chemin = ? WHERE id = ?`, chemin, id); err != nil {
		return 0, err
	}
	if err := ecrireChiffre(d, chemin, io.NewSectionReader(archive, 0, taille)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if err := journal.Ecrire(ctx, d.DB, acteurID, parNom, nil, action, detail); err != nil {
		return id, err
	}
	return id, nil
}

// ErrIntrouvable signals an unknown script or source element, or one from
// a disabled source.
var ErrIntrouvable = errors.New("script introuvable")

// CopierSource imports script id of an active source, as is, as an
// ordinary script filed in the folder it has in its source. Same errors
// as Importer, plus ErrIntrouvable.
//
// The element's data are read here and not by sources.Ouvrir: the sources
// package validates the manifests with this package.
func CopierSource(ctx context.Context, d *app.Deps, elementID int64, parID int64) (int64, error) {
	e, err := lireElement(ctx, d, elementID)
	if err != nil {
		return 0, err
	}
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(e.donnees)))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	clair, err := d.Cles.Lecteur(f)
	if err != nil {
		return 0, err
	}
	z, err := io.ReadAll(io.LimitReader(clair, TailleMaxArchive+1))
	if err != nil {
		return 0, err
	}
	return importerDe(ctx, d, bytes.NewReader(z), int64(len(z)), parID,
		provenance{ElementID: e.ID, Source: e.Source, Dossier: e.Dossier})
}

// verifier checks each entry of the archive (path, type, number, actually
// decompressed size) and returns the root folder ("" if the files are
// flat) and the content of relais.yaml.
func verifier(z *zip.Reader) (string, []byte, error) {
	if len(z.File) > maxEntrees {
		return "", nil, refus("archive de plus de %d fichiers", maxEntrees)
	}
	var annonce uint64
	for _, f := range z.File {
		if !manifeste.CheminSur(strings.TrimSuffix(f.Name, "/")) {
			return "", nil, refus("chemin refusé dans l'archive : %q", f.Name)
		}
		if mode := f.Mode(); !mode.IsDir() && !mode.IsRegular() {
			return "", nil, refus("fichier spécial refusé dans l'archive : %q", f.Name)
		}
		annonce += f.UncompressedSize64
	}
	if annonce > uint64(maxDecompresse) {
		return "", nil, refus("archive de plus de %d Mio une fois décompressée", maxDecompresse>>20)
	}

	racine, err := dossierRacine(z)
	if err != nil {
		return "", nil, err
	}
	nomManifeste := path.Join(racine, "relais.yaml")
	var manifeste []byte
	reste := maxDecompresse
	for _, f := range z.File {
		if f.Mode().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", nil, refus("archive .zip illisible : %s", f.Name)
		}
		var dest io.Writer = io.Discard
		var tampon strings.Builder
		if f.Name == nomManifeste {
			dest = &tampon
		}
		n, err := io.Copy(dest, io.LimitReader(rc, reste+1))
		rc.Close()
		if n > reste {
			return "", nil, refus("archive de plus de %d Mio une fois décompressée", maxDecompresse>>20)
		}
		if err != nil {
			return "", nil, refus("archive .zip illisible : %s", f.Name)
		}
		reste -= n
		if f.Name == nomManifeste {
			if n > maxManifeste {
				return "", nil, refus("relais.yaml trop long")
			}
			manifeste = []byte(tampon.String())
		}
	}
	if manifeste == nil {
		return "", nil, refus("relais.yaml absent de l'archive")
	}
	return racine, manifeste, nil
}

// dossierRacine returns the single folder that contains all the files, or
// "" if files are at the root of the archive.
func dossierRacine(z *zip.Reader) (string, error) {
	racines := map[string]bool{}
	aPlat := false
	for _, f := range z.File {
		nom := strings.TrimSuffix(f.Name, "/")
		premier, _, imbrique := strings.Cut(nom, "/")
		if !imbrique && !f.Mode().IsDir() {
			aPlat = true
			continue
		}
		racines[premier] = true
	}
	if aPlat {
		return "", nil
	}
	if len(racines) != 1 {
		return "", refus("archive avec plusieurs dossiers racine")
	}
	for r := range racines {
		return r, nil
	}
	return "", refus("archive vide")
}

func contient(z *zip.Reader, nom string) bool {
	for _, f := range z.File {
		if f.Name == nom && f.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// ecrireChiffre encrypts src into <Donnees>/chemin, through a temporary
// file in the same folder renamed at the end.
func ecrireChiffre(d *app.Deps, chemin string, src io.Reader) (err error) {
	final := filepath.Join(d.Cfg.Donnees, chemin)
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(final), ".import-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	w, err := d.Cles.Ecrivain(tmp)
	if err != nil {
		return err
	}
	if _, err = io.Copy(w, src); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), final)
}

var sansAccent = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "á", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "í", "i",
	"ô", "o", "ö", "o", "ó", "o",
	"ù", "u", "û", "u", "ü", "u", "ú", "u",
	"ç", "c", "ñ", "n", "ÿ", "y", "œ", "oe", "æ", "ae",
)

// normaliser returns a slug: lowercase, [a-z0-9-], dashes not repeated.
func normaliser(s string) string {
	s = sansAccent.Replace(strings.ToLower(s))
	var b strings.Builder
	tiret := false
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			tiret = false
		} else if !tiret && b.Len() > 0 {
			b.WriteByte('-')
			tiret = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}
