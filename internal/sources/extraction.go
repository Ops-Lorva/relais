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

	"github.com/Ops-Lorva/relais/internal/scripts"
)

// Bornes d'une archive de source, contre les archives hostiles. Variables
// pour les tests.
var (
	maxArchive int64 = 64 << 20  // archive compressée
	maxFichier int64 = 16 << 20  // chaque fichier
	maxEntrees       = 2000      // entrées de l'archive
	maxTotal   int64 = 256 << 20 // tous les fichiers, décompressés
	maxYAML    int64 = 256 << 10 // un manifeste
)

// Noms des manifestes d'un dépôt de source.
const (
	manifesteDepot   = "relais-library.yaml"
	manifesteScript  = "relais.yaml"
	manifesteFichier = "fichier.yaml"
)

// dateZip est la date des entrées des archives de scripts : fixe, pour
// qu'un même script donne toujours la même archive, donc la même empreinte.
var dateZip = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// lu est un élément lu dans le dossier extrait d'une source.
type lu struct {
	Type      string // "script" | "fichier"
	Chemin    string // relatif à la racine du dépôt : dossier d'un script, fichier d'une configuration
	Dossier   string // dossier d'affichage : cisco/ios
	Nom       string
	Version   string
	Manifeste string
	Fichier   string // nom du fichier d'une configuration
	Taille    int64
	SHA512    string
	MD5       string
	zip       []byte // archive d'import d'un script
	disque    string // chemin du fichier d'une configuration
}

// contenu ouvre le contenu stocké de l'élément : l'archive zip d'un script,
// le fichier d'une configuration.
func (e *lu) contenu() (io.ReadCloser, error) {
	if e.Type == "script" {
		return io.NopCloser(bytes.NewReader(e.zip)), nil
	}
	return os.Open(e.disque)
}

// compteur compte les octets lus.
type compteur struct {
	r io.Reader
	n int64
}

func (c *compteur) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// extraire décompresse l'archive tar.gz r dans dest, qui doit exister :
// premier niveau retiré ; chemins absolus, « .. », liens, fichiers
// spéciaux, doublons et dépassements de bornes refusés. Une erreur arrête
// tout : dest peut alors contenir un début d'extraction, jamais rien au-dehors.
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
				mode = 0o700 // exécutable d'un script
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
	// La fin du flux gzip compte aussi dans la taille de l'archive.
	if _, err := io.Copy(io.Discard, io.LimitReader(gz, maxArchive)); err != nil {
		return fmt.Errorf("archive tar.gz illisible : %v", err)
	}
	if c.n > maxArchive {
		return tropGrosse
	}
	return nil
}

// ecrireFichier crée cible, qui ne doit pas exister, avec le contenu de r.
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

// sousRacine rend le nom d'une entrée sans son premier niveau ("" pour le
// dossier racine lui-même), et faux si le chemin est refusé : absolu,
// « .. », « . » ou composant vide, barre oblique inverse, octet nul.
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

// enteteDepot est relais-library.yaml.
type enteteDepot struct {
	Format      int    `yaml:"format"`
	Nom         string `yaml:"nom"`
	Description string `yaml:"description"`
}

// manifesteFichierLu est le fichier.yaml d'une configuration.
type manifesteFichierLu struct {
	Nom           string       `yaml:"nom"`
	Fichier       string       `yaml:"fichier"`
	Type          string       `yaml:"type"`
	Compatibilite listeOuTexte `yaml:"compatibilite"`
	Notes         string       `yaml:"notes"`
}

// listeOuTexte accepte une liste YAML ou un texte seul.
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

// lireYAML lit un petit fichier YAML.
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

// lireEntete valide relais-library.yaml à la racine.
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

// lire lit le dépôt extrait dans racine. err est fatale (relais-library.yaml
// absent ou invalide) ; errs liste les éléments ignorés et les fichiers
// refusés, chaque erreur préfixée du chemin fautif.
func lire(racine string) (elements []lu, errs []error, err error) {
	if err := lireEntete(racine); err != nil {
		return nil, nil, err
	}
	slugs := map[string]string{}
	element := "" // dossier de l'élément en cours : rien n'y est cherché d'autre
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

// fautes préfixe chaque ligne des erreurs de err par ou.
func fautes(ou string, err error) []error {
	var l []error
	for _, ligne := range strings.Split(err.Error(), "\n") {
		l = append(l, fmt.Errorf("%s : %s", ou, ligne))
	}
	return l
}

// dossierAffiche rend le dossier d'affichage d'un élément : son dossier
// parent, sans le premier niveau scripts/ ou configs/.
func dossierAffiche(rel string) string {
	parent := path.Dir(rel)
	if parent == "." {
		return ""
	}
	premier, reste, _ := strings.Cut(parent, "/")
	if premier == "scripts" || premier == "configs" {
		return reste
	}
	return parent
}

// lireScript lit le script du dossier : relais.yaml validé par
// scripts.LireManifeste, exécutable présent, identifiant unique dans le
// dépôt. Le script est mis dans une archive zip au format d'import.
func lireScript(dossier, rel string, slugs map[string]string) (lu, []error) {
	ou := rel + "/" + manifesteScript
	brut, err := lireYAML(filepath.Join(dossier, manifesteScript))
	if err != nil {
		return lu{}, fautes(ou, err)
	}
	m, err := scripts.LireManifeste(brut)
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
	l := lu{Type: "script", Chemin: rel, Dossier: dossierAffiche(rel), Nom: m.Nom, Version: m.Version, Manifeste: string(brut), zip: z}
	l.Taille, l.SHA512, l.MD5, _ = empreintes(bytes.NewReader(z))
	return l, nil
}

// zipper met les fichiers réguliers du dossier dans une archive zip, sous
// le dossier racine slug, dans l'ordre des noms et à date fixe.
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

// lireFichier lit la configuration du dossier : fichier.yaml (nom,
// fichier, type obligatoires ; compatibilite, notes facultatifs) et son
// fichier, à côté de lui.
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
	l := lu{Type: "fichier", Chemin: rel + "/" + m.Fichier, Dossier: dossierAffiche(rel), Nom: m.Nom, Manifeste: string(brut),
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

// empreintes rend la taille, le SHA-512 et le MD5 de r.
func empreintes(r io.Reader) (int64, string, string, error) {
	s, m := sha512.New(), md5.New()
	n, err := io.Copy(io.MultiWriter(s, m), r)
	return n, hexa(s), hexa(m), err
}

func hexa(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// VerifierDossier vérifie un dossier de source, comme une synchronisation
// le ferait de son archive extraite, et rend les erreurs trouvées ; nil si
// le dossier est valide. Sert à `relais-hub check-library <dossier>`.
func VerifierDossier(dossier string) []error {
	_, errs, err := lire(dossier)
	if err != nil {
		return []error{err}
	}
	return errs
}
