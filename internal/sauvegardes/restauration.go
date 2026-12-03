package sauvegardes

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Refus d'une restauration. Aucun ne touche au dossier de données.
var (
	ErrHubEnMarche      = errors.New("le hub tourne sur ce dossier de données : l'arrêter avant de restaurer")
	ErrAutreCle         = errors.New("archive faite avec une autre clé maîtresse")
	ErrSchemaPlusRecent = errors.New("archive d'un hub plus récent")
	ErrDonneesPresentes = errors.New("le dossier de données contient déjà des données : relancer avec --force pour les mettre de côté")
)

// fichierVerrouHub, dans le dossier de données, est tenu par le hub en
// marche et par une restauration.
const fichierVerrouHub = ".hub.verrou"

// VerrouillerHub prend le verrou du dossier de données ; ErrHubEnMarche si
// un autre processus (hub, restauration) le tient.
func VerrouillerHub(donnees string) (liberer func(), err error) {
	if err := os.MkdirAll(donnees, 0o700); err != nil {
		return nil, err
	}
	liberer, err = verrouiller(filepath.Join(donnees, fichierVerrouHub))
	if errors.Is(err, ErrEnCours) {
		return nil, ErrHubEnMarche
	}
	return liberer, err
}

// Rapport résume une restauration.
type Rapport struct {
	Archive    string
	VersionHub string
	CreeLe     string
	Fichiers   int    // entrées restaurées, base comprise
	AncienEtat string // dossier où l'état précédent a été déplacé ; vide s'il n'y en avait pas
}

// Restaurer restaure l'archive chemin dans cfg.Donnees, hub arrêté. Avant
// de toucher à quoi que ce soit : marqueur et format, empreinte de la clé
// maîtresse, migrations connues de ce binaire, puis extraction à côté
// (.restauration-<date>) des seules entrées du manifeste, chemins, tailles
// et sommes vérifiés, et intégrité de la base. Ensuite seulement, si des
// données sont en place, il faut forcer : elles sont déplacées dans
// avant-restauration-<date>, jamais supprimées, et l'extraction prend leur
// place. La restauration est inscrite au journal de la base restaurée.
func Restaurer(ctx context.Context, cfg app.Config, chemin, motDePasse string, forcer bool, maintenant time.Time) (Rapport, error) {
	liberer, err := VerrouillerHub(cfg.Donnees)
	if err != nil {
		return Rapport{}, err
	}
	defer liberer()

	z, err := zip.OpenReader(chemin)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		if errors.Is(err, os.ErrNotExist) {
			return Rapport{}, err
		}
		return Rapport{}, fmt.Errorf("%w : %v", ErrPasUneArchive, err)
	}
	defer z.Close()
	m, err := lireManifeste(&z.Reader, motDePasse)
	if err != nil {
		return Rapport{}, err
	}
	cles, err := chiffrement.NouveauTrousseau(cfg.Cle)
	if err != nil {
		return Rapport{}, err
	}
	if m.EmpreinteCle != EmpreinteCle(cles) {
		return Rapport{}, ErrAutreCle
	}
	connues, err := migrationsConnues(ctx)
	if err != nil {
		return Rapport{}, err
	}
	for _, v := range m.Migrations {
		if !connues[v] {
			return Rapport{}, fmt.Errorf("%w : installer au moins la version %s (migration %s inconnue)", ErrSchemaPlusRecent, m.VersionHub, v)
		}
	}
	if err := verifierEntrees(m); err != nil {
		return Rapport{}, err
	}

	stamp := maintenant.UTC().Format(formatDate)
	extraction, err := dossierLibre(cfg.Donnees, ".restauration-"+stamp)
	if err != nil {
		return Rapport{}, err
	}
	if err := extraire(ctx, &z.Reader, m, extraction, motDePasse); err != nil {
		os.RemoveAll(extraction) // l'extraction de cet appel seulement
		return Rapport{}, err
	}

	presents, err := enPlace(cfg, filepath.Base(extraction))
	if err != nil {
		os.RemoveAll(extraction)
		return Rapport{}, err
	}
	if len(presents) > 0 && !forcer {
		os.RemoveAll(extraction)
		return Rapport{}, fmt.Errorf("%w (%s)", ErrDonneesPresentes, strings.Join(presents, ", "))
	}

	r := Rapport{Archive: filepath.Base(chemin), VersionHub: m.VersionHub, CreeLe: m.CreeLe, Fichiers: len(m.Entrees)}
	if len(presents) > 0 {
		if r.AncienEtat, err = dossierLibre(cfg.Donnees, prefixeAvant+stamp); err != nil {
			return r, err
		}
		for _, nom := range presents {
			if err := os.Rename(filepath.Join(cfg.Donnees, nom), filepath.Join(r.AncienEtat, nom)); err != nil {
				return r, fmt.Errorf("mise de côté de %s dans %s : %w", nom, r.AncienEtat, err)
			}
		}
	}
	if err := installer(cfg.Donnees, extraction); err != nil {
		return r, err
	}
	synchroniserDossier(cfg.Donnees)

	db, err := store.Ouvrir(ctx, filepath.Join(cfg.Donnees, entreeBase))
	if err != nil {
		return r, fmt.Errorf("base restaurée : %w", err)
	}
	defer db.Close()
	err = journal.Ecrire(ctx, db, LigneDeCommande.ID, LigneDeCommande.Nom, nil, "journal.backup_restored", r.Archive+" · "+m.CreeLe)
	return r, err
}

// migrationsConnues rend les migrations de ce binaire : celles qu'il
// applique à une base neuve, en mémoire.
func migrationsConnues(ctx context.Context) (map[string]bool, error) {
	db, err := store.Ouvrir(ctx, ":memory:")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	l, err := listerMigrations(ctx, db)
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, v := range l {
		m[v] = true
	}
	return m, nil
}

// verifierEntrees refuse un manifeste dont un chemin n'est pas sûr, en
// double, ou sans la base.
func verifierEntrees(m Manifeste) error {
	vus := map[string]bool{}
	for _, e := range m.Entrees {
		if !cheminSur(e.Chemin) {
			return fmt.Errorf("%w : entrée refusée %q", ErrPasUneArchive, e.Chemin)
		}
		if vus[e.Chemin] || e.Taille < 0 || len(e.SHA256) != 2*sha256.Size {
			return fmt.Errorf("%w : entrée %q invalide", ErrPasUneArchive, e.Chemin)
		}
		vus[e.Chemin] = true
	}
	if !vus[entreeBase] {
		return fmt.Errorf("%w : pas de %s au manifeste", ErrPasUneArchive, entreeBase)
	}
	return nil
}

// extraire pose dans dest les entrées du manifeste, et elles seules, en
// vérifiant taille et somme, puis contrôle l'intégrité de la base.
func extraire(ctx context.Context, z *zip.Reader, m Manifeste, dest, motDePasse string) error {
	for _, e := range m.Entrees {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := fichierDe(z, e.Chemin)
		if f == nil {
			return fmt.Errorf("%s : au manifeste, absente de l'archive", e.Chemin)
		}
		if err := extraireEntree(f, e, filepath.Join(dest, filepath.FromSlash(e.Chemin)), motDePasse); err != nil {
			return err
		}
	}
	db, err := sql.Open("sqlite3", dsn(filepath.Join(dest, entreeBase)))
	if err != nil {
		return err
	}
	defer db.Close()
	return verifierIntegrite(ctx, db)
}

func extraireEntree(f *zip.File, e Entree, dest, motDePasse string) error {
	src, err := ouvrirEntree(f, motDePasse)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	sortie, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer sortie.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(sortie, h), io.LimitReader(src, e.Taille+1))
	if err != nil {
		return fmt.Errorf("%s : %w", e.Chemin, err)
	}
	if n != e.Taille || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		return fmt.Errorf("%s : taille ou somme SHA-256 fausse (archive altérée)", e.Chemin)
	}
	return sortie.Close()
}

// enPlace rend les noms de premier niveau du dossier de données qu'une
// restauration remplace : tout, sauf les fichiers cachés (verrous,
// extractions), les états déjà mis de côté et le fichier de la clé
// maîtresse s'il s'y trouve.
func enPlace(cfg app.Config, extraction string) ([]string, error) {
	entrees, err := os.ReadDir(cfg.Donnees)
	if err != nil {
		return nil, err
	}
	cle, _ := filepath.Abs(cfg.FichierCle)
	var l []string
	for _, e := range entrees {
		nom := e.Name()
		abs, _ := filepath.Abs(filepath.Join(cfg.Donnees, nom))
		if nom == extraction || strings.HasPrefix(nom, ".") || strings.HasPrefix(nom, prefixeAvant) ||
			(cfg.FichierCle != "" && abs == cle) {
			continue
		}
		l = append(l, nom)
	}
	return l, nil
}

// installer déplace l'extraction à sa place : la base, puis chaque
// élément de premier niveau de data/.
func installer(donnees, extraction string) error {
	if err := os.Rename(filepath.Join(extraction, entreeBase), filepath.Join(donnees, entreeBase)); err != nil {
		return err
	}
	racine := filepath.Join(extraction, strings.TrimSuffix(prefixeDonnees, "/"))
	entrees, err := os.ReadDir(racine)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entrees {
		if err := os.Rename(filepath.Join(racine, e.Name()), filepath.Join(donnees, e.Name())); err != nil {
			return err
		}
	}
	// Dossiers désormais vides.
	os.Remove(racine)
	return os.Remove(extraction)
}

// dossierLibre crée dans parent un dossier nommé base, ou base-1, base-2…
// s'il existe déjà : deux restaurations dans la même seconde ne
// partagent jamais leur dossier.
func dossierLibre(parent, base string) (string, error) {
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	for i := range 1000 {
		nom := base
		if i > 0 {
			nom += "-" + strconv.Itoa(i)
		}
		chemin := filepath.Join(parent, nom)
		err := os.Mkdir(chemin, 0o700)
		if err == nil {
			return chemin, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("aucun nom libre pour %s dans %s", base, parent)
}
