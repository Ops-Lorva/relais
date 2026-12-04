package scripts

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/signature"
	"golang.org/x/sys/unix"
)

// Magasin, dans l'état de l'agent :
//
//	scripts/<slug>/<version>/script.zip, script.json   signés, vérifiés
//	scripts/publies.json                                liste reçue du hub (visible)
//	scripts-locaux/<slug>/<version>/script.zip, local.json   déposés sur le boîtier
//
// L'archive est gardée telle quelle, revérifiée à chaque lancement et
// extraite dans le dossier de l'exécution. Rien n'est jamais supprimé.
const (
	dossierMagasin = "scripts"
	dossierLocaux  = "scripts-locaux"
	fichierPublies = "publies.json"
	fichierArchive = "script.zip"
)

// Bornes d'une archive (celles de l'import du hub).
const (
	tailleMaxArchive       = 20 << 20
	maxEntrees             = 1000
	maxDecompresse   int64 = 100 << 20
	maxManifeste     int64 = 256 << 10
)

var (
	motifSlug    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	motifVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_~-]{0,63}$`)
)

func nomSur(slug, version string) bool {
	return motifSlug.MatchString(slug) && motifVersion.MatchString(version) && !strings.Contains(version, "..")
}

// entree est un script du magasin, prêt à lancer.
type entree struct {
	Script Script
	zip    []byte
	racine string // dossier racine dans l'archive, "" à plat
}

// infoLocale décrit un dépôt local.
type infoLocale struct {
	Identifiant string `json:"identifiant"`
	Depose      int64  `json:"depose"`
}

type magasin struct {
	dossier string
	conf    *confiance
	mu      sync.Mutex
}

func refusArchive(format string, a ...any) error {
	return fmt.Errorf("%w : %s", ErrArchive, fmt.Sprintf(format, a...))
}

// lireArchive vérifie chaque entrée d'une archive (chemin, type, nombre,
// taille décompressée) et rend son dossier racine et son manifeste.
func lireArchive(b []byte) (string, manifeste.Manifeste, error) {
	var m manifeste.Manifeste
	if len(b) > tailleMaxArchive {
		return "", m, refusArchive("archive de plus de 20 Mio")
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return "", m, refusArchive("archive .zip illisible")
	}
	if len(z.File) > maxEntrees {
		return "", m, refusArchive("archive de plus de %d fichiers", maxEntrees)
	}
	var annonce uint64
	for _, f := range z.File {
		if !manifeste.CheminSur(strings.TrimSuffix(f.Name, "/")) {
			return "", m, refusArchive("chemin refusé : %q", f.Name)
		}
		if mode := f.Mode(); !mode.IsDir() && !mode.IsRegular() {
			return "", m, refusArchive("fichier spécial refusé : %q", f.Name)
		}
		annonce += f.UncompressedSize64
	}
	if annonce > uint64(maxDecompresse) {
		return "", m, refusArchive("archive trop grosse une fois décompressée")
	}
	racine, err := dossierRacine(z)
	if err != nil {
		return "", m, err
	}
	brut, err := lireEntree(z, path.Join(racine, "relais.yaml"), maxManifeste)
	if err != nil {
		return "", m, err
	}
	if m, err = manifeste.Lire(brut); err != nil {
		return "", m, refusArchive("%v", err)
	}
	if _, err := lireEntree(z, path.Join(racine, m.Executable), maxDecompresse); err != nil {
		return "", m, refusArchive("executable : %s absent", m.Executable)
	}
	return racine, m, nil
}

func lireEntree(z *zip.Reader, nom string, limite int64) ([]byte, error) {
	for _, f := range z.File {
		if f.Name != nom || !f.Mode().IsRegular() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, refusArchive("%s illisible", nom)
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, limite+1))
		if err != nil || int64(len(b)) > limite {
			return nil, refusArchive("%s illisible ou trop long", nom)
		}
		return b, nil
	}
	return nil, refusArchive("%s absent de l'archive", nom)
}

// dossierRacine rend le dossier unique qui contient tous les fichiers, ou
// "" si des fichiers sont à la racine de l'archive.
func dossierRacine(z *zip.Reader) (string, error) {
	racines := map[string]bool{}
	for _, f := range z.File {
		premier, _, imbrique := strings.Cut(strings.TrimSuffix(f.Name, "/"), "/")
		if !imbrique && !f.Mode().IsDir() {
			return "", nil
		}
		racines[premier] = true
	}
	if len(racines) != 1 {
		return "", refusArchive("archive vide ou à plusieurs dossiers racine")
	}
	for r := range racines {
		return r, nil
	}
	return "", nil
}

// extraire écrit le contenu de l'archive (racine ôtée) dans dest, créé
// pour l'occasion : dossiers 0700, fichiers 0600, exécutable (et
// fichiers marqués exécutables) 0700. Jamais à travers un lien.
func extraire(b []byte, racine, executable, dest string) error {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return refusArchive("archive .zip illisible")
	}
	if err := os.Mkdir(dest, 0o700); err != nil {
		return err
	}
	reste := maxDecompresse
	for _, f := range z.File {
		nom := strings.TrimSuffix(f.Name, "/")
		if racine != "" {
			var ok bool
			if nom, ok = strings.CutPrefix(nom, racine+"/"); !ok {
				continue
			}
		}
		if nom == "" || !manifeste.CheminSur(nom) {
			continue
		}
		cible := filepath.Join(dest, filepath.FromSlash(nom))
		if f.Mode().IsDir() {
			if err := os.MkdirAll(cible, 0o700); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return refusArchive("fichier spécial refusé : %q", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(cible), 0o700); err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if nom == executable || f.Mode()&0o100 != 0 {
			mode = 0o700
		}
		n, err := ecrireEntree(f, cible, mode, reste)
		if err != nil {
			return err
		}
		reste -= n
	}
	return nil
}

func ecrireEntree(f *zip.File, cible string, mode os.FileMode, reste int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, refusArchive("%s illisible", f.Name)
	}
	defer rc.Close()
	w, err := os.OpenFile(cible, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(w, io.LimitReader(rc, reste+1))
	if errFermer := w.Close(); err == nil {
		err = errFermer
	}
	if err == nil && n > reste {
		err = refusArchive("archive trop grosse une fois décompressée")
	}
	return n, err
}

// verifierPublie contrôle une archive signée : nom, taille, empreinte,
// signature de la charge relais-script-v1 par une clé de confiance.
func (g *magasin) verifierPublie(p agentproto.ScriptPublie, b []byte) error {
	if !nomSur(p.Slug, p.Version) {
		return fmt.Errorf("%w : nom %q %q", ErrSignature, p.Slug, p.Version)
	}
	h := sha256.Sum256(b)
	if p.SHA256 != hex.EncodeToString(h[:]) || (p.Taille != 0 && p.Taille != int64(len(b))) {
		return fmt.Errorf("%w : empreinte de %s@%s", ErrSignature, p.Slug, p.Version)
	}
	if !g.conf.verifier(p.CleID, signature.ChargeScript(p.Slug, p.Version, h[:]), p.Signature) {
		return fmt.Errorf("%w : signature de %s@%s", ErrSignature, p.Slug, p.Version)
	}
	return nil
}

// ajouterPublie vérifie et garde une archive signée (sans la rendre
// visible : fixerListe).
func (g *magasin) ajouterPublie(p agentproto.ScriptPublie, b []byte) error {
	if err := g.verifierPublie(p, b); err != nil {
		return err
	}
	if _, _, err := lireArchive(b); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	d := filepath.Join(g.dossier, dossierMagasin, p.Slug, p.Version)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	j, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := agentclient.EcrireFichier(filepath.Join(d, fichierArchive), b); err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(d, "script.json"), j)
}

// present dit si une version signée est déjà gardée et toujours valide.
func (g *magasin) present(p agentproto.ScriptPublie) bool {
	e, err := g.publie(p.Slug, p.Version)
	return err == nil && e.Script.Slug == p.Slug && g.description(p.Slug, p.Version).SHA256 == p.SHA256
}

func (g *magasin) description(slug, version string) agentproto.ScriptPublie {
	var p agentproto.ScriptPublie
	if b, err := agentclient.LireFichier(filepath.Join(g.dossier, dossierMagasin, slug, version, "script.json")); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

// publie relit et revérifie une archive signée gardée.
func (g *magasin) publie(slug, version string) (entree, error) {
	if !nomSur(slug, version) {
		return entree{}, ErrInconnu
	}
	d := filepath.Join(g.dossier, dossierMagasin, slug, version)
	b, err := agentclient.LireFichier(filepath.Join(d, fichierArchive))
	if errors.Is(err, fs.ErrNotExist) {
		return entree{}, ErrInconnu
	}
	if err != nil {
		return entree{}, err
	}
	p := g.description(slug, version)
	if p.Slug != slug || p.Version != version {
		return entree{}, fmt.Errorf("%w : description de %s@%s", ErrSignature, slug, version)
	}
	if err := g.verifierPublie(p, b); err != nil {
		return entree{}, err
	}
	racine, m, err := lireArchive(b)
	if err != nil {
		return entree{}, err
	}
	public := p.Public
	if public == "" {
		public = m.Public
	}
	return entree{Script: Script{Slug: slug, Version: version, Nom: m.Nom, Public: public, Manifeste: m}, zip: b, racine: racine}, nil
}

// local relit un script déposé sur le boîtier.
func (g *magasin) local(slug, version string) (entree, error) {
	if !nomSur(slug, version) {
		return entree{}, ErrInconnu
	}
	b, err := agentclient.LireFichier(filepath.Join(g.dossier, dossierLocaux, slug, version, fichierArchive))
	if errors.Is(err, fs.ErrNotExist) {
		return entree{}, ErrInconnu
	}
	if err != nil {
		return entree{}, err
	}
	racine, m, err := lireArchive(b)
	if err != nil {
		return entree{}, err
	}
	return entree{Script: Script{Slug: slug, Version: version, Nom: m.Nom, Public: "technicien", Local: true, Manifeste: m}, zip: b, racine: racine}, nil
}

// deposerLocal garde un script déposé par un technicien. Une version déjà
// déposée est renommée <version>.remplace-<date>, jamais écrasée.
func (g *magasin) deposerLocal(identifiant string, r io.Reader) (Script, error) {
	b, err := io.ReadAll(io.LimitReader(r, tailleMaxArchive+1))
	if err != nil {
		return Script{}, err
	}
	racine, m, err := lireArchive(b)
	if err != nil {
		return Script{}, err
	}
	slug := normaliser(path.Base(racine))
	if racine == "" || slug == "" {
		slug = normaliser(m.Nom)
	}
	version := strings.TrimSpace(m.Version)
	if version == "" {
		version = "0.1.0"
	}
	if !nomSur(slug, version) {
		return Script{}, refusArchive("nom ou version %q %q", slug, version)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	d := filepath.Join(g.dossier, dossierLocaux, slug, version)
	if _, err := os.Lstat(d); err == nil {
		if err := os.Rename(d, d+".remplace-"+time.Now().Format("20060102-150405.000000000")); err != nil {
			return Script{}, err
		}
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return Script{}, err
	}
	if err := agentclient.EcrireFichier(filepath.Join(d, fichierArchive), b); err != nil {
		return Script{}, err
	}
	j, _ := json.Marshal(infoLocale{Identifiant: identifiant, Depose: time.Now().Unix()})
	if err := agentclient.EcrireFichier(filepath.Join(d, "local.json"), j); err != nil {
		return Script{}, err
	}
	return Script{Slug: slug, Version: version, Nom: m.Nom, Public: "technicien", Local: true, Manifeste: m}, nil
}

// normaliser rend un slug : minuscules sans accent, chiffres, tirets.
func normaliser(s string) string {
	s = strings.NewReplacer("à", "a", "â", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i",
		"ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c").Replace(strings.ToLower(s))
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

// fixerListe garde la liste reçue du hub : ses scripts (gardés et
// vérifiés) sont les seuls signés visibles.
func (g *magasin) fixerListe(s agentproto.Scripts) error {
	j, err := json.Marshal(s)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(g.dossier, dossierMagasin), 0o700); err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(g.dossier, dossierMagasin, fichierPublies), j)
}

func (g *magasin) liste() agentproto.Scripts {
	var s agentproto.Scripts
	if b, err := agentclient.LireFichier(filepath.Join(g.dossier, dossierMagasin, fichierPublies)); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func (g *magasin) versionListe() int64 { return g.liste().Version }

// visible dit si slug@version est dans la liste publiée.
func (g *magasin) visible(slug, version string) bool {
	return slices.ContainsFunc(g.liste().Liste, func(p agentproto.ScriptPublie) bool { return p.Slug == slug && p.Version == version })
}

// permisClient dit si un script se propose en mode client : publié
// « client », signé, sans paramètre fichier, identifiant ni mot de passe.
func permisClient(s Script) bool {
	if s.Local || s.Public != "client" {
		return false
	}
	for _, p := range s.Manifeste.Parametres {
		if p.Type == "fichier" || p.Type == "identifiant" || p.Type == "mot_de_passe" {
			return false
		}
	}
	return true
}

// lister rend les scripts visibles : publiés (liste du hub), puis locaux
// pour un technicien.
func (g *magasin) lister(technicien bool) []Script {
	var l []Script
	for _, p := range g.liste().Liste {
		e, err := g.publie(p.Slug, p.Version)
		if err != nil || (!technicien && !permisClient(e.Script)) {
			continue
		}
		l = append(l, e.Script)
	}
	if technicien {
		slugs, _ := os.ReadDir(filepath.Join(g.dossier, dossierLocaux))
		for _, s := range slugs {
			versions, _ := os.ReadDir(filepath.Join(g.dossier, dossierLocaux, s.Name()))
			for _, v := range versions {
				if strings.Contains(v.Name(), ".remplace-") {
					continue
				}
				if e, err := g.local(s.Name(), v.Name()); err == nil {
					l = append(l, e.Script)
				}
			}
		}
	}
	sort.SliceStable(l, func(i, j int) bool {
		if l[i].Local != l[j].Local {
			return !l[i].Local
		}
		if l[i].Slug != l[j].Slug {
			return l[i].Slug < l[j].Slug
		}
		return l[i].Version < l[j].Version
	})
	return l
}
