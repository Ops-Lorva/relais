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

// Le manifeste vit dans internal/manifeste, paquet pur partagé avec
// l'agent ; ces alias gardent les noms connus du hub.
type (
	Manifeste = manifeste.Manifeste
	Parametre = manifeste.Parametre
	Textes    = manifeste.Textes
)

// LireManifeste lit et valide un relais.yaml (manifeste.Lire).
func LireManifeste(b []byte) (Manifeste, error) { return manifeste.Lire(b) }

// TailleMaxArchive est la taille maximale d'un .zip importé.
const TailleMaxArchive = 20 << 20

// Bornes d'une archive, contre les bombes de décompression. Variables pour
// les tests.
var (
	maxEntrees           = 1000
	maxDecompresse int64 = 100 << 20
	maxManifeste   int64 = 256 << 10
)

// slugMax est la longueur maximale d'un identifiant de script (motif du
// magasin des boîtiers).
const slugMax = 64

// versionDefaut est la version d'un script dont le manifeste n'en donne pas.
const versionDefaut = "0.1.0"

// ErrExiste signale un script déjà importé dans la même version.
var ErrExiste = errors.New("ce script existe déjà dans cette version")

// ErrArchive signale une archive refusée ; son message, en français, est
// traduit à l'affichage (Erreurs).
type ErrArchive struct{ Err error }

func (e *ErrArchive) Error() string { return e.Err.Error() }
func (e *ErrArchive) Unwrap() error { return e.Err }

func refus(format string, a ...any) error {
	return &ErrArchive{fmt.Errorf(format, a...)}
}

// Importer valide une archive .zip de script, la stocke chiffrée dans
// <Donnees>/scripts/<id>.zip.rlv et crée le script à l'état brouillon.
// parID est l'utilisateur qui importe (0 = système). Rend ErrExiste si le
// même slug existe dans la même version, *ErrArchive si l'archive est refusée.
func Importer(ctx context.Context, d *app.Deps, archive io.ReaderAt, taille int64, parID int64) (int64, error) {
	return importerDe(ctx, d, archive, taille, parID, provenance{})
}

// provenance est l'élément de source d'où vient une copie ; la valeur
// zéro est un import.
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
	// Les boîtiers refusent un identifiant de plus de 64 caractères : le
	// refuser ici plutôt qu'à la signature.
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

// ErrIntrouvable signale un script ou un élément de source inconnu, ou
// d'une source désactivée.
var ErrIntrouvable = errors.New("script introuvable")

// CopierSource importe le script id d'une source active, tel quel, comme
// un script ordinaire rangé dans le dossier qu'il a dans sa source. Mêmes
// erreurs qu'Importer, plus ErrIntrouvable.
//
// Les données de l'élément sont lues ici et non par sources.Ouvrir : le
// paquet sources valide les manifestes avec ce paquet-ci.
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

// verifier contrôle chaque entrée de l'archive (chemin, type, nombre,
// taille réellement décompressée) et rend le dossier racine ("" si les
// fichiers sont à plat) et le contenu de relais.yaml.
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

// dossierRacine rend le dossier unique qui contient tous les fichiers, ou
// "" si des fichiers sont à la racine de l'archive.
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

// ecrireChiffre chiffre src dans <Donnees>/chemin, par un fichier
// temporaire du même dossier renommé à la fin.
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

// normaliser rend un slug : minuscules, [a-z0-9-], tirets non répétés.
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
