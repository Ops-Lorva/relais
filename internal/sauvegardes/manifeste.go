package sauvegardes

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Noms des entrées d'une archive.
const (
	entreeManifeste = "manifest.json"
	entreeBase      = "relais.db"
	prefixeDonnees  = "data/"
)

// tailleMaxManifeste borne la lecture du manifeste.
const tailleMaxManifeste = 64 << 20

// Manifeste décrit une archive ; il est sa première entrée.
type Manifeste struct {
	Marqueur     string   `json:"marqueur"`
	Format       int      `json:"format"`
	VersionHub   string   `json:"version_hub"`
	Migrations   []string `json:"migrations"`
	CreeLe       string   `json:"cree_le"`
	EmpreinteCle string   `json:"empreinte_cle"`
	Entrees      []Entree `json:"entrees"`
}

// Entree est un fichier de l'archive, vérifié à la restauration.
type Entree struct {
	Chemin string `json:"chemin"`
	Taille int64  `json:"taille"`
	SHA256 string `json:"sha256"`
}

// Refus de lecture d'une archive.
var (
	ErrPasUneArchive      = errors.New("ce fichier n'est pas une archive de sauvegarde Relais")
	ErrMotDePasseRequis   = errors.New("archive scellée : mot de passe requis")
	ErrMauvaisMotDePasse  = errors.New("mot de passe de l'archive incorrect")
	ErrChiffrementInconnu = errors.New("chiffrement ZIP non pris en charge (seul AES est lu)")
)

// lireManifeste lit et contrôle le manifeste d'une archive ouverte.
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

// fichierDe rend l'entrée nommée nom, nil si absente.
func fichierDe(z *zip.Reader, nom string) *zip.File {
	for _, f := range z.File {
		if f.Name == nom {
			return f
		}
	}
	return nil
}

// cheminSur dit si une entrée du manifeste peut être extraite : la base,
// ou un fichier sous data/ dont le chemin est relatif, sans « . » ni
// « .. », sans séparateur Windows ni octet nul, et dont le premier
// élément n'est pas réservé (base, états mis de côté, fichiers cachés).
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

// exclu dit si un nom du dossier de données reste hors des archives (et
// en place à la restauration) : la base et ses fichiers annexes, les
// fichiers cachés (temporaires, verrous), les états mis de côté par une
// restauration. racine : nom de premier niveau.
func exclu(nom string, racine bool) bool {
	if strings.HasPrefix(nom, ".") {
		return true
	}
	if !racine {
		return false
	}
	return nom == entreeBase || strings.HasPrefix(nom, entreeBase+"-") ||
		strings.HasPrefix(nom, prefixeAvant) || nom == "tmp"
}
