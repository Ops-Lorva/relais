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
	"log"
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

// Refusals of a restore. None touches the data folder.
var (
	ErrHubEnMarche      = errors.New("le hub tourne sur ce dossier de données : l'arrêter avant de restaurer")
	ErrAutreCle         = errors.New("archive faite avec une autre clé maîtresse")
	ErrSchemaPlusRecent = errors.New("archive d'un hub plus récent")
	ErrDonneesPresentes = errors.New("le dossier de données contient déjà des données : relancer avec --force pour les mettre de côté")
)

// fichierVerrouHub, in the data folder, is held by the running hub and by
// a restore.
const fichierVerrouHub = ".hub.verrou"

// VerrouillerHub takes the data folder's lock; ErrHubEnMarche if another
// process (hub, restore) holds it.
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

// ErrRestoreInterrupted: the data folder holds the marker of a restore
// that did not finish.
var ErrRestoreInterrupted = errors.New("restore interrupted")

// RestoreMarker, in the data folder, exists from before the first change
// a restore makes to the data folder until the restore has finished.
const RestoreMarker = ".restore-in-progress"

// Steps after which afterStep is called.
const (
	stepMarker    = "marker"
	stepSetAside  = "set-aside"
	stepInstalled = "installed"
)

// afterStep is called after each step of a restore that changes the data
// folder; replaced by the tests to simulate a crash.
var afterStep = func(string) error { return nil }

// CheckRestore returns ErrRestoreInterrupted, saying what to do, if a
// restore of donnees did not finish: the hub must not start on a data
// folder half replaced.
func CheckRestore(donnees string) error {
	chemin := filepath.Join(donnees, RestoreMarker)
	b, err := os.ReadFile(chemin)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %s unreadable: %v", ErrRestoreInterrupted, chemin, err)
	}
	archive, precedents := lireMarqueur(b)
	if archive == "" {
		archive = "<archive>"
	}
	garde := "no previous data had been set aside"
	if len(precedents) > 0 {
		garde = "previous data kept in " + strings.Join(precedents, ", ")
	}
	return fmt.Errorf("%w: the data folder %s is incomplete, the hub will not start on it; "+
		"run again: relais-hub restore %s --force (%s; marker %s, removed by the restore once done)",
		ErrRestoreInterrupted, donnees, archive, garde, chemin)
}

// Rapport summarises a restore.
type Rapport struct {
	Archive    string
	VersionHub string
	CreeLe     string
	Fichiers   int    // restored entries, database included
	AncienEtat string // folder the previous state was moved to; empty if there was none
}

// Restaurer restores archive chemin into cfg.Donnees, hub stopped. Before
// touching anything: marker and format, master key fingerprint,
// migrations known to this binary, then extraction alongside
// (.restauration-<date>) of the manifest's entries only, paths, sizes and
// sums checked, and database integrity. Only then, if data are in place,
// forcing is needed: they are moved into avant-restauration-<date>, never
// deleted, and the extraction takes their place, under RestoreMarker until
// the end. The restored database closes its web sessions and is recorded
// in its log; extractions left by killed restores are then removed.
func Restaurer(ctx context.Context, cfg app.Config, chemin, motDePasse string, forcer bool, maintenant time.Time) (Rapport, error) {
	liberer, err := VerrouillerHub(cfg.Donnees)
	if err != nil {
		return Rapport{}, err
	}
	defer liberer()
	// A rotation left half done is finished first, never mixed with a
	// restore.
	if err := CheckRotation(cfg.Donnees); err != nil {
		return Rapport{}, err
	}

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
		os.RemoveAll(extraction) // this call's extraction only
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
	}
	// From here on the data folder changes: the marker, durable before the
	// first move, makes the hub refuse to start until a restore finishes.
	// Any error below leaves it in place.
	if err := ecrireMarqueur(cfg.Donnees, chemin, r.AncienEtat); err != nil {
		os.RemoveAll(extraction) // this call's extraction only
		return r, fmt.Errorf("restore marker: %w", err)
	}
	if err := afterStep(stepMarker); err != nil {
		return r, err
	}
	for _, nom := range presents {
		if err := os.Rename(filepath.Join(cfg.Donnees, nom), filepath.Join(r.AncienEtat, nom)); err != nil {
			return r, fmt.Errorf("mise de côté de %s dans %s : %w", nom, r.AncienEtat, err)
		}
	}
	if err := afterStep(stepSetAside); err != nil {
		return r, err
	}
	if err := installer(cfg.Donnees, extraction); err != nil {
		return r, err
	}
	synchroniserDossier(cfg.Donnees)
	if err := afterStep(stepInstalled); err != nil {
		return r, err
	}

	// Opening migrates an archive of an older schema: the sessions are
	// closed on the current one.
	db, err := store.Ouvrir(ctx, filepath.Join(cfg.Donnees, entreeBase))
	if err != nil {
		return r, fmt.Errorf("base restaurée : %w", err)
	}
	defer db.Close()
	if err := closeSessions(ctx, db); err != nil {
		return r, fmt.Errorf("base restaurée : sessions : %w", err)
	}
	if err := journal.Ecrire(ctx, db, LigneDeCommande.ID, LigneDeCommande.Nom, nil, "journal.backup_restored", r.Archive+" · "+m.CreeLe); err != nil {
		return r, err
	}
	removeStaleExtractions(cfg.Donnees)
	if err := os.Remove(filepath.Join(cfg.Donnees, RestoreMarker)); err != nil {
		return r, fmt.Errorf("restore marker: %w", err)
	}
	return r, syncDir(cfg.Donnees)
}

// Lines of the marker.
const (
	ligneArchive   = "archive "
	lignePrecedent = "previous "
)

// lireMarqueur returns the archive and the folders of previous data named
// by a marker.
func lireMarqueur(b []byte) (archive string, precedents []string) {
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case strings.HasPrefix(l, ligneArchive):
			archive = strings.TrimPrefix(l, ligneArchive)
		case strings.HasPrefix(l, lignePrecedent):
			precedents = append(precedents, strings.TrimPrefix(l, lignePrecedent))
		}
	}
	return archive, precedents
}

// ecrireMarqueur durably writes into donnees the marker of the restore of
// archive. The folders of previous data named by the marker of an
// interrupted restore are kept, before precedent (if not empty): they hold
// the data of before the first attempt.
func ecrireMarqueur(donnees, archive, precedent string) error {
	chemin := filepath.Join(donnees, RestoreMarker)
	var precedents []string
	if b, err := os.ReadFile(chemin); err == nil {
		_, precedents = lireMarqueur(b)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if precedent != "" {
		precedents = append(precedents, precedent)
	}
	if abs, err := filepath.Abs(archive); err == nil {
		archive = abs
	}
	contenu := ligneArchive + archive + "\n"
	for _, p := range precedents {
		contenu += lignePrecedent + p + "\n"
	}
	temp := chemin + ".tmp"
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(contenu); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp, chemin); err != nil {
		return err
	}
	return syncDir(donnees)
}

// syncDir makes the creations, renames and removals in dossier durable.
func syncDir(dossier string) error {
	f, err := os.Open(dossier)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// closeSessions closes, in a restored database, the web sessions, their
// elevations and the pending WebAuthn challenges (login, second factor,
// enrolment): an old archive must not revive sessions closed since.
// Accounts, factors, API keys and invitations stay.
func closeSessions(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"elevations", "defis_webauthn", "sessions_web"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return fmt.Errorf("%s : %w", table, err)
		}
	}
	return tx.Commit()
}

// removeStaleExtractions removes the extraction folders (.restauration-*)
// left in donnees by killed restores. Real folders only: a symbolic link
// is neither followed nor removed.
func removeStaleExtractions(donnees string) {
	entrees, err := os.ReadDir(donnees)
	if err != nil {
		log.Printf("sauvegardes: stale extractions: %v", err)
		return
	}
	for _, e := range entrees {
		if !strings.HasPrefix(e.Name(), ".restauration-") || !e.IsDir() {
			continue
		}
		if err := os.RemoveAll(filepath.Join(donnees, e.Name())); err != nil {
			log.Printf("sauvegardes: stale extraction %s: %v", e.Name(), err)
		}
	}
}

// migrationsConnues returns this binary's migrations: those it applies to
// a fresh database, in memory.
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

// verifierEntrees refuses a manifest one of whose paths is unsafe,
// duplicated, or without the database.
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

// extraire puts into dest the manifest's entries, and those alone,
// checking size and sum, then checks the database's integrity.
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
	if err := copierEntree(src, e, sortie); err != nil {
		return err
	}
	return sortie.Close()
}

// copierEntree copies the content src of entry e into w, checking its
// size and SHA-256 sum against the manifest.
func copierEntree(src io.Reader, e Entree, w io.Writer) error {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(src, e.Taille+1))
	if err != nil {
		return fmt.Errorf("%s : %w", e.Chemin, err)
	}
	if n != e.Taille || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		return fmt.Errorf("%s : taille ou somme SHA-256 fausse (archive altérée)", e.Chemin)
	}
	return nil
}

// enPlace returns the top-level names of the data folder that a restore
// replaces: everything, except hidden files (locks, extractions), states
// already set aside and the master key file if it is there.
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
		if nom == extraction || strings.HasPrefix(nom, ".") || strings.HasPrefix(nom, prefixeAvant) || strings.HasPrefix(nom, prefixeAvantRotation) ||
			(cfg.FichierCle != "" && abs == cle) {
			continue
		}
		l = append(l, nom)
	}
	return l, nil
}

// installer moves the extraction into place: the database, then each
// top-level element of data/.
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
	// Folders now empty.
	os.Remove(racine)
	return os.Remove(extraction)
}

// dossierLibre creates in parent a folder named base, or base-1, base-2…
// if it already exists: two restores in the same second never share
// their folder.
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
