package sauvegardes

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Names of an archive's entries.
const (
	entreeManifeste = "manifest.json"
	entreeBase      = "relais.db"
	prefixeDonnees  = "data/"
)

// tailleMaxManifeste bounds the read of the manifest.
const tailleMaxManifeste = 64 << 20

// Manifeste describes an archive; it is its first entry.
type Manifeste struct {
	Marqueur     string   `json:"marqueur"`
	Format       int      `json:"format"`
	VersionHub   string   `json:"version_hub"`
	Migrations   []string `json:"migrations"`
	CreeLe       string   `json:"cree_le"`
	EmpreinteCle string   `json:"empreinte_cle"`
	Entrees      []Entree `json:"entrees"`
}

// Entree is a file of the archive, checked at restore.
type Entree struct {
	Chemin string `json:"chemin"`
	Taille int64  `json:"taille"`
	SHA256 string `json:"sha256"`
}

// Refusals to read an archive.
var (
	ErrPasUneArchive      = errors.New("ce fichier n'est pas une archive de sauvegarde Relais")
	ErrMotDePasseRequis   = errors.New("archive scellée : mot de passe requis")
	ErrMauvaisMotDePasse  = errors.New("mot de passe de l'archive incorrect")
	ErrChiffrementInconnu = errors.New("chiffrement ZIP non pris en charge (seul AES est lu)")
)

// lireManifeste reads and checks the manifest of an open archive.
func lireManifeste(z *zip.Reader, motDePasse string) (Manifeste, error) {
	var m Manifeste
	f := fichierDe(z, entreeManifeste)
	if f == nil {
		return m, fmt.Errorf("%w : pas de %s", ErrPasUneArchive, entreeManifeste)
	}
	r, err := ouvrirEntree(f, motDePasse)
	if err != nil {
		return m, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, tailleMaxManifeste))
	if err != nil {
		return m, fmt.Errorf("%s illisible : %w", entreeManifeste, err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("%w : %s mal formé", ErrPasUneArchive, entreeManifeste)
	}
	if m.Marqueur != Marqueur {
		return m, fmt.Errorf("%w : marqueur %q", ErrPasUneArchive, m.Marqueur)
	}
	if m.Format < 1 || m.Format > FormatVersion {
		return m, fmt.Errorf("%w : format %d, ce hub lit le format %d", ErrPasUneArchive, m.Format, FormatVersion)
	}
	return m, nil
}

// fichierDe returns the entry named nom, nil if absent.
func fichierDe(z *zip.Reader, nom string) *zip.File {
	for _, f := range z.File {
		if f.Name == nom {
			return f
		}
	}
	return nil
}

// cheminSur says whether a manifest entry can be extracted: the database,
// or a file under data/ whose path is relative, without "." or "..",
// without a Windows separator or a null byte, and whose first element is
// not reserved (database, states set aside, hidden files).
func cheminSur(chemin string) bool {
	if chemin == entreeBase {
		return true
	}
	reste, ok := strings.CutPrefix(chemin, prefixeDonnees)
	if !ok || reste == "" || strings.ContainsAny(chemin, "\\:\x00") {
		return false
	}
	parties := strings.Split(reste, "/")
	for _, p := range parties {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	return !exclu(parties[0], true)
}

// exclu says whether a name of the data folder stays out of the archives
// (and in place at restore): the database and its side files, hidden
// files (temporary, locks), states set aside by a restore. racine:
// top-level name.
func exclu(nom string, racine bool) bool {
	if strings.HasPrefix(nom, ".") {
		return true
	}
	if !racine {
		return false
	}
	return nom == entreeBase || strings.HasPrefix(nom, entreeBase+"-") ||
		strings.HasPrefix(nom, prefixeAvant) || strings.HasPrefix(nom, prefixeAvantRotation) || nom == "tmp"
}
