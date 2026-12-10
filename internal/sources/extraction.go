package sources

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Ops-Lorva/relais/internal/rangement"
	"github.com/Ops-Lorva/relais/internal/scripts"
)

// Bounds of a source archive, against hostile archives. Variables for the
// tests.
var (
	maxArchive int64 = 64 << 20  // compressed archive
	maxFichier int64 = 16 << 20  // each file
	maxEntrees       = 2000      // archive entries
	maxTotal   int64 = 256 << 20 // all the files, decompressed
	maxYAML    int64 = 256 << 10 // one manifest
)

// Names of the manifests of a source repository.
const (
	manifesteDepot   = "relais-library.yaml"
	manifesteScript  = "relais.yaml"
	manifesteFichier = "fichier.yaml"
)

// dateZip is the date of the entries of the script archives: fixed, so
// that the same script always gives the same archive, hence the same hash.
var dateZip = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// lu is an element read in a source's extracted folder.
type lu struct {
	Type      string // "script" | "fichier"
	Chemin    string // relative to the repository root: a script's folder, a configuration's file
	Dossier   string // display folder: cisco/ios
	Nom       string
	Version   string
	Manifeste string
	Fichier   string // file name of a configuration
	Taille    int64
	SHA512    string
	MD5       string
	zip       []byte // import archive of a script
	disque    string // path of a configuration's file
}

// contenu opens the element's stored content: the zip archive of a
// script, the file of a configuration.
func (e *lu) contenu() (io.ReadCloser, error) {
	if e.Type == "script" {
		return io.NopCloser(bytes.NewReader(e.zip)), nil
	}
	return os.Open(e.disque)
}

// compteur counts the bytes read.
type compteur struct {
	r io.Reader
	n int64
}

func (c *compteur) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// extraire decompresses tar.gz archive r into dest, which must exist:
// first level removed; absolute paths, "..", links, special files,
// duplicates and bound overruns refused. An error stops everything: dest
// may then contain a partial extraction, never anything outside.
func extraire(r io.Reader, dest string) error {
	c := &compteur{r: r}
	tropGrosse := fmt.Errorf("archive de plus de %d Mio", maxArchive>>20)
	gz, err := gzip.NewReader(c)
	if err != nil {
		return errors.New("archive tar.gz illisible")
	}
	tr := tar.NewReader(gz)
	entrees := 0
	var total int64
	for {
		h, err := tr.Next()
		if c.n > maxArchive {
			return tropGrosse
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("archive tar.gz illisible : %v", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if entrees++; entrees > maxEntrees {
			return fmt.Errorf("archive de plus de %d entrées", maxEntrees)
		}
		rel, ok := sousRacine(h.Name)
		if !ok {
			return fmt.Errorf("chemin refusé dans l'archive : %q", h.Name)
		}
		cible := filepath.Join(dest, filepath.FromSlash(rel))
		switch h.Typeflag {
		case tar.TypeDir:
			if rel != "" {
				if err := os.MkdirAll(cible, 0o700); err != nil {
					return err
				}
			}
		case tar.TypeReg, tar.TypeRegA:
			if rel == "" {
				return fmt.Errorf("fichier hors du dossier racine de l'archive : %q", h.Name)
			}
			if h.Size > maxFichier {
				return fmt.Errorf("%s : fichier de plus de %d Mio", rel, maxFichier>>20)
			}
			if total += h.Size; total > maxTotal {
				return fmt.Errorf("archive de plus de %d Mio une fois décompressée", maxTotal>>20)
			}
			mode := os.FileMode(0o600)
			if h.Mode&0o111 != 0 {
				mode = 0o700 // a script's executable
			}
			if err := ecrireFichier(cible, rel, mode, tr); err != nil {
				return err
			}
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("lien refusé dans l'archive : %q", h.Name)
		default:
			return fmt.Errorf("fichier spécial refusé dans l'archive : %q", h.Name)
		}
	}
	// The end of the gzip stream also counts in the archive's size.
	if _, err := io.Copy(io.Discard, io.LimitReader(gz, maxArchive)); err != nil {
		return fmt.Errorf("archive tar.gz illisible : %v", err)
	}
	if c.n > maxArchive {
		return tropGrosse
	}
	return nil
}

// ecrireFichier creates cible, which must not exist, with the content of
// r.
func ecrireFichier(cible, rel string, mode os.FileMode, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(cible), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(cible, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s : en double dans l'archive", rel)
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(r, maxFichier)); err != nil {
		f.Close()
		return fmt.Errorf("archive tar.gz illisible : %v", err)
	}
	return f.Close()
}

// sousRacine returns an entry's name without its first level ("" for the
// root folder itself), and false if the path is refused: absolute, "..",
// "." or empty component, backslash, null byte.
func sousRacine(nom string) (string, bool) {
	if nom == "" || strings.ContainsAny(nom, "\\\x00") || strings.HasPrefix(nom, "/") {
		return "", false
	}
	parties := strings.Split(strings.TrimSuffix(nom, "/"), "/")
	for i, p := range parties {
		if p == ".." || (i > 0 && (p == "" || p == ".")) {
			return "", false
		}
	}
	return strings.Join(parties[1:], "/"), true
}

// enteteDepot is relais-library.yaml.
type enteteDepot struct {
	Format      int    `yaml:"format"`
	Nom         string `yaml:"nom"`
	Description string `yaml:"description"`
}

// manifesteFichierLu is the fichier.yaml of a configuration.
type manifesteFichierLu struct {
	Nom           string       `yaml:"nom"`
	Fichier       string       `yaml:"fichier"`
	Type          string       `yaml:"type"`
	Compatibilite listeOuTexte `yaml:"compatibilite"`
	Notes         string       `yaml:"notes"`
}

// listeOuTexte accepts a YAML list or a single text.
type listeOuTexte []string

func (l *listeOuTexte) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*l = []string{n.Value}
		return nil
	}
	var s []string
	if err := n.Decode(&s); err != nil {
		return err
	}
	*l = s
	return nil
}

// lireYAML reads a small YAML file.
func lireYAML(chemin string) ([]byte, error) {
	f, err := os.Open(chemin)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxYAML+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxYAML {
		return nil, errors.New("trop long")
	}
	return b, nil
}

// lireEntete validates relais-library.yaml at the root.
func lireEntete(racine string) error {
	b, err := lireYAML(filepath.Join(racine, manifesteDepot))
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New(manifesteDepot + " : absent")
	}
	if err != nil {
		return fmt.Errorf("%s : %v", manifesteDepot, err)
	}
	var e enteteDepot
	if err := yaml.Unmarshal(b, &e); err != nil {
		return fmt.Errorf("%s : illisible : %v", manifesteDepot, err)
	}
	var fautes []string
	if e.Format != 1 {
		fautes = append(fautes, fmt.Sprintf("format : %d, 1 attendu", e.Format))
	}
	if strings.TrimSpace(e.Nom) == "" {
		fautes = append(fautes, "nom : absent")
	}
	if strings.TrimSpace(e.Description) == "" {
		fautes = append(fautes, "description : absent")
	}
	if fautes != nil {
		return fmt.Errorf("%s : %s", manifesteDepot, strings.Join(fautes, " ; "))
	}
	return nil
}

// lire reads the repository extracted in racine. err is fatal
// (relais-library.yaml missing or invalid); errs lists the ignored
// elements and the refused files, each error prefixed with the faulty
// path.
func lire(racine string) (elements []lu, errs []error, err error) {
	if err := lireEntete(racine); err != nil {
		return nil, nil, err
	}
	slugs := map[string]string{}
	element := "" // folder of the current element: nothing else is looked for in it
	err = filepath.WalkDir(racine, func(chemin string, e fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(racine, chemin)
		rel = filepath.ToSlash(rel)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s : %v", rel, err))
			return nil
		}
		if e.IsDir() {
			if e.Name() == ".git" {
				return filepath.SkipDir
			}
			if element != "" && strings.HasPrefix(rel+"/", element+"/") {
				return nil
			}
			element = ""
			if _, err := os.Lstat(filepath.Join(chemin, manifesteScript)); err == nil {
				element = rel
				if l, fautes := lireScript(chemin, rel, slugs); fautes != nil {
					errs = append(errs, fautes...)
				} else {
					elements = append(elements, l)
				}
			} else if _, err := os.Lstat(filepath.Join(chemin, manifesteFichier)); err == nil {
				element = rel
				if l, fautes := lireFichier(chemin, rel); fautes != nil {
					errs = append(errs, fautes...)
				} else {
					elements = append(elements, l)
				}
			}
			return nil
		}
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			errs = append(errs, fmt.Errorf("%s : lien refusé", rel))
		case !e.Type().IsRegular():
			errs = append(errs, fmt.Errorf("%s : fichier spécial refusé", rel))
		default:
			if info, err := e.Info(); err == nil && info.Size() > maxFichier {
				errs = append(errs, fmt.Errorf("%s : fichier de plus de %d Mio", rel, maxFichier>>20))
			}
		}
		return nil
	})
	return elements, errs, err
}

// fautes prefixes each line of err's errors with ou.
func fautes(ou string, err error) []error {
	var l []error
	for _, ligne := range strings.Split(err.Error(), "\n") {
		l = append(l, fmt.Errorf("%s : %s", ou, ligne))
	}
	return l
}

// lireScript reads the folder's script: relais.yaml validated by
// scripts.LireManifeste, executable present, identifier unique in the
// repository. The script is put into a zip archive in the import format.
func lireScript(dossier, rel string, slugs map[string]string) (lu, []error) {
	ou := rel + "/" + manifesteScript
	brut, err := lireYAML(filepath.Join(dossier, manifesteScript))
	if err != nil {
		return lu{}, fautes(ou, err)
	}
	m, err := scripts.LireManifeste(brut)
	if err == nil {
		err = m.RolesRetires()
	}
	if err != nil {
		return lu{}, fautes(ou, err)
	}
	if info, err := os.Lstat(filepath.Join(dossier, filepath.FromSlash(m.Executable))); err != nil || !info.Mode().IsRegular() {
		return lu{}, fautes(ou, fmt.Errorf("executable : %s absent du dossier", m.Executable))
	}
	slug := strings.ToLower(path.Base(rel))
	if autre, ok := slugs[slug]; ok {
		return lu{}, fautes(ou, fmt.Errorf("identifiant %s déjà pris par %s", slug, autre))
	}
	z, err := zipper(dossier, slug)
	if err != nil {
		return lu{}, fautes(ou, err)
	}
	if len(z) > scripts.TailleMaxArchive {
		return lu{}, fautes(ou, fmt.Errorf("script de plus de %d Mio", scripts.TailleMaxArchive>>20))
	}
	slugs[slug] = rel
	l := lu{Type: "script", Chemin: rel, Dossier: rangement.Dossier(rel), Nom: m.Nom, Version: m.Version, Manifeste: string(brut), zip: z}
	l.Taille, l.SHA512, l.MD5, _ = empreintes(bytes.NewReader(z))
	return l, nil
}

// zipper puts the folder's regular files into a zip archive, under the
// root folder slug, in name order and at a fixed date.
func zipper(dossier, slug string) ([]byte, error) {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	err := filepath.WalkDir(dossier, func(chemin string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(dossier, chemin)
		info, err := e.Info()
		if err != nil {
			return err
		}
		h := &zip.FileHeader{Name: slug + "/" + filepath.ToSlash(rel), Method: zip.Deflate, Modified: dateZip}
		h.SetMode(info.Mode().Perm())
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		f, err := os.Open(chemin)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, io.LimitReader(f, maxFichier))
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// lireFichier reads the folder's configuration: fichier.yaml (nom,
// fichier, type mandatory; compatibilite, notes optional) and its file,
// next to it.
func lireFichier(dossier, rel string) (lu, []error) {
	ou := rel + "/" + manifesteFichier
	brut, err := lireYAML(filepath.Join(dossier, manifesteFichier))
	if err != nil {
		return lu{}, fautes(ou, err)
	}
	var m manifesteFichierLu
	if err := yaml.Unmarshal(brut, &m); err != nil {
		return lu{}, fautes(ou, fmt.Errorf("fichier.yaml illisible : %v", err))
	}
	var errs []error
	if strings.TrimSpace(m.Nom) == "" {
		errs = append(errs, errors.New("nom : absent"))
	}
	if strings.TrimSpace(m.Type) == "" {
		errs = append(errs, errors.New("type : absent"))
	}
	var info fs.FileInfo
	switch {
	case m.Fichier == "":
		errs = append(errs, errors.New("fichier : absent"))
	case strings.ContainsAny(m.Fichier, "/\\\x00") || m.Fichier == "." || m.Fichier == ".." || m.Fichier == manifesteFichier:
		errs = append(errs, fmt.Errorf("fichier : nom %q refusé", m.Fichier))
	default:
		info, err = os.Lstat(filepath.Join(dossier, m.Fichier))
		switch {
		case err != nil || !info.Mode().IsRegular():
			errs = append(errs, fmt.Errorf("fichier : %s absent du dossier", m.Fichier))
		case info.Size() > maxFichier:
			errs = append(errs, fmt.Errorf("fichier : %s de plus de %d Mio", m.Fichier, maxFichier>>20))
		}
	}
	if errs != nil {
		return lu{}, fautes(ou, errors.Join(errs...))
	}
	l := lu{Type: "fichier", Chemin: rel + "/" + m.Fichier, Dossier: rangement.Dossier(rel), Nom: m.Nom, Manifeste: string(brut),
		Fichier: m.Fichier, disque: filepath.Join(dossier, m.Fichier)}
	f, err := os.Open(l.disque)
	if err != nil {
		return lu{}, fautes(ou, err)
	}
	defer f.Close()
	if l.Taille, l.SHA512, l.MD5, err = empreintes(f); err != nil {
		return lu{}, fautes(ou, err)
	}
	return l, nil
}

// empreintes returns the size, the SHA-512 and the MD5 of r.
func empreintes(r io.Reader) (int64, string, string, error) {
	s, m := sha512.New(), md5.New()
	n, err := io.Copy(io.MultiWriter(s, m), r)
	return n, hexa(s), hexa(m), err
}

func hexa(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// VerifierDossier checks a source folder, as a synchronisation would do
// with its extracted archive, and returns the errors found; nil if the
// folder is valid. Serves `relais-hub check-library <dossier>`.
func VerifierDossier(dossier string) []error {
	_, errs, err := lire(dossier)
	if err != nil {
		return []error{err}
	}
	return errs
}
