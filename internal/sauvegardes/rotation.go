package sauvegardes

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Change of master key (relais-hub rotate-key), hub stopped.
//
// Everything the master key protects is an RLV1 object (chiffrement):
// database fields and files of the data folder, each with its own object
// key wrapped by the master key in a 79-byte header. Only that header is
// rewritten, the blocks stay as they are. The hub's publishing keys are
// the one exception: sealed by a key derived from the master key, they
// are resealed. The work is done on a copy of the data folder
// (.rotation-staging-<date>), read back with the new key; only then the
// current data are moved into avant-rotation-<date>, never deleted, and
// the copy takes their place, under RotationMarker until the end.

// Refusals and failures of a change of master key.
var (
	ErrSameKey             = errors.New("the new master key is the current one")
	ErrAlreadyRotated      = errors.New("the data are already sealed by the new master key: set it as RELAIS_MASTER_KEY or RELAIS_MASTER_KEY_FILE and start the hub")
	ErrRotationInterrupted = errors.New("master key rotation interrupted")
)

// RotationMarker, in the data folder, exists from before the first change
// a rotation makes to the data folder until it has finished.
const RotationMarker = ".rotation-in-progress"

const (
	// prefixeAvantRotation names the folder of the data set aside.
	prefixeAvantRotation = "avant-rotation-"
	// prefixeCopieRotation names the working copy, hidden.
	prefixeCopieRotation = ".rotation-staging-"
	// margeRotation: free space required beyond the size of the copy.
	margeRotation = 64 << 20
)

// Phases recorded in the marker.
const (
	phaseMiseDeCote = "set-aside"
	phaseInstall    = "install"
)

// afterRotationStep is called after each step of a rotation that changes
// the data folder; replaced by the tests to simulate a crash.
var afterRotationStep = func(string) error { return nil }

// RotationReport summarises a change of master key. Locations are
// "table.column #rowid" or paths under the data folder; never a value.
type RotationReport struct {
	Values         map[string]int // rewrapped values, by "table.column"
	PublishingKeys int            // resealed publishing keys
	Files          int            // rewrapped files
	Copied         int            // files copied unchanged (not encrypted)
	Unreadable     []string       // objects already unreadable with the old key, carried over as they were
	OtherKey       []string       // RLV1 objects of neither key, carried over as they were
	Skipped        []string       // neither file, folder nor link: not carried over
	PreviousState  string         // folder the previous data were moved to
	Resumed        bool           // an interrupted rotation was finished
}

// CheckRotation returns ErrRotationInterrupted, saying what to do, if a
// rotation of donnees did not finish: the hub must not start on a data
// folder half replaced.
func CheckRotation(donnees string) error {
	chemin := filepath.Join(donnees, RotationMarker)
	b, err := os.ReadFile(chemin)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %s unreadable: %v", ErrRotationInterrupted, chemin, err)
	}
	m := lireMarqueurRotation(b)
	return fmt.Errorf("%w: the data folder %s is incomplete, the hub will not start on it; "+
		"run again: relais-hub rotate-key, with the same old and new master keys (previous data kept in %s; marker %s, removed once done)",
		ErrRotationInterrupted, donnees, m.precedent, chemin)
}

// marqueurRotation is the content of RotationMarker.
type marqueurRotation struct {
	copie, precedent, phase string
}

func lireMarqueurRotation(b []byte) marqueurRotation {
	var m marqueurRotation
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case strings.HasPrefix(l, "staging "):
			m.copie = strings.TrimPrefix(l, "staging ")
		case strings.HasPrefix(l, lignePrecedent):
			m.precedent = strings.TrimPrefix(l, lignePrecedent)
		case strings.HasPrefix(l, "phase "):
			m.phase = strings.TrimPrefix(l, "phase ")
		}
	}
	return m
}

// ecrireMarqueurRotation durably writes m into donnees.
func ecrireMarqueurRotation(donnees string, m marqueurRotation) error {
	chemin := filepath.Join(donnees, RotationMarker)
	contenu := "staging " + m.copie + "\n" + lignePrecedent + m.precedent + "\n" + "phase " + m.phase + "\n"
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

// RotateMasterKey re-seals the data folder of cfg, sealed by cfg.Cle,
// under the master key nouvelle; the hub must be stopped (its lock is
// taken). An interrupted rotation is finished, provided the same keys
// are given. Neither key nor any decrypted value is written anywhere.
func RotateMasterKey(ctx context.Context, cfg app.Config, nouvelle []byte, exclus []string, maintenant time.Time) (RotationReport, error) {
	r := RotationReport{Values: map[string]int{}}
	liberer, err := VerrouillerHub(cfg.Donnees)
	if err != nil {
		return r, err
	}
	defer liberer()
	if err := CheckRestore(cfg.Donnees); err != nil {
		return r, err
	}
	ancien, err := chiffrement.NouveauTrousseau(cfg.Cle)
	if err != nil {
		return r, err
	}
	nouveau, err := chiffrement.NouveauTrousseau(nouvelle)
	if err != nil {
		return r, err
	}
	if bytes.Equal(cfg.Cle, nouvelle) {
		return r, ErrSameKey
	}

	if b, err := os.ReadFile(filepath.Join(cfg.Donnees, RotationMarker)); err == nil {
		m := lireMarqueurRotation(b)
		if err := reprendreRotation(ctx, cfg, m, nouveau); err != nil {
			return r, err
		}
		r.PreviousState, r.Resumed = m.precedent, true
		return r, basculer(ctx, cfg, m, exclus)
	} else if !errors.Is(err, os.ErrNotExist) {
		return r, err
	}

	if err := temoinDe(ctx, filepath.Join(cfg.Donnees, entreeBase), ancien, nouveau); err != nil {
		return r, err
	}
	removeStaleStaging(cfg.Donnees)
	noms, err := aDeplacer(cfg, exclus)
	if err != nil {
		return r, err
	}
	if err := placeSuffisante(cfg.Donnees, noms); err != nil {
		return r, err
	}
	stamp := maintenant.UTC().Format(formatDate)
	copie, err := dossierLibre(cfg.Donnees, prefixeCopieRotation+stamp)
	if err != nil {
		return r, err
	}
	if err := preparerCopie(ctx, cfg, copie, noms, ancien, nouveau, &r); err != nil {
		os.RemoveAll(copie) // this call's working copy only
		return r, err
	}
	if r.PreviousState, err = dossierLibre(cfg.Donnees, prefixeAvantRotation+stamp); err != nil {
		os.RemoveAll(copie)
		return r, err
	}
	// From here on the data folder changes: the marker, durable before the
	// first move, makes the hub refuse to start until the rotation ends.
	m := marqueurRotation{copie: copie, precedent: r.PreviousState, phase: phaseMiseDeCote}
	if err := ecrireMarqueurRotation(cfg.Donnees, m); err != nil {
		os.RemoveAll(copie)
		return r, fmt.Errorf("rotation marker: %w", err)
	}
	if err := afterRotationStep(stepMarker); err != nil {
		return r, err
	}
	return r, basculer(ctx, cfg, m, exclus)
}

// temoinDe checks that the database at chemin is sealed by ancien.
func temoinDe(ctx context.Context, chemin string, ancien, nouveau *chiffrement.Trousseau) error {
	if _, err := os.Stat(chemin); err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", dsn(chemin))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var temoin []byte
	if err := db.QueryRowContext(ctx, `SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin); err != nil {
		return fmt.Errorf("master key witness: %w", err)
	}
	if err := ancien.VerifierTemoin(temoin); err != nil {
		if nouveau.VerifierTemoin(temoin) == nil {
			return ErrAlreadyRotated
		}
		return fmt.Errorf("the current master key does not match this database: %w", err)
	}
	return nil
}

// reprendreRotation checks, before finishing the rotation of marker m,
// that its copy was made for nouveau.
func reprendreRotation(ctx context.Context, cfg app.Config, m marqueurRotation, nouveau *chiffrement.Trousseau) error {
	base := filepath.Join(m.copie, entreeBase)
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		base = filepath.Join(cfg.Donnees, entreeBase) // already installed
	}
	db, err := sql.Open("sqlite3", dsn(base))
	if err != nil {
		return err
	}
	defer db.Close()
	var temoin []byte
	if err := db.QueryRowContext(ctx, `SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin); err != nil {
		return fmt.Errorf("%w: master key witness of %s: %v", ErrRotationInterrupted, base, err)
	}
	if err := nouveau.VerifierTemoin(temoin); err != nil {
		return fmt.Errorf("%w: the new master key is not the one of the interrupted rotation", ErrRotationInterrupted)
	}
	return nil
}

// aDeplacer returns the top-level names of the data folder a rotation
// replaces: everything but hidden files (locks, markers, working copies),
// states set aside, the master key files and the backup folder.
func aDeplacer(cfg app.Config, exclus []string) ([]string, error) {
	entrees, err := os.ReadDir(cfg.Donnees)
	if err != nil {
		return nil, err
	}
	garder := map[string]bool{}
	for _, c := range append([]string{cfg.FichierCle, cfg.Sauvegardes}, exclus...) {
		if c == "" {
			continue
		}
		if abs, err := filepath.Abs(c); err == nil {
			garder[abs] = true
		}
	}
	var l []string
	for _, e := range entrees {
		nom := e.Name()
		abs, _ := filepath.Abs(filepath.Join(cfg.Donnees, nom))
		if strings.HasPrefix(nom, ".") || strings.HasPrefix(nom, prefixeAvant) || strings.HasPrefix(nom, prefixeAvantRotation) || garder[abs] {
			continue
		}
		l = append(l, nom)
	}
	sort.Strings(l)
	return l, nil
}

// placeSuffisante refuses a rotation the file system cannot hold: the
// copy takes as much room as the data it replaces.
func placeSuffisante(donnees string, noms []string) error {
	var total int64
	for _, nom := range noms {
		filepath.WalkDir(filepath.Join(donnees, nom), func(_ string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				if info, err := e.Info(); err == nil {
					total += info.Size()
				}
			}
			return nil
		})
	}
	var s syscall.Statfs_t
	if err := syscall.Statfs(donnees, &s); err != nil {
		return err
	}
	libre := int64(s.Bavail) * int64(s.Bsize)
	if libre < total+margeRotation {
		return fmt.Errorf("not enough free space in %s: %d MiB needed for the copy, %d MiB free", donnees, (total+margeRotation)>>20, libre>>20)
	}
	return nil
}

// removeStaleStaging removes the working copies left by killed rotations
// that had not yet changed the data folder. Real folders only.
func removeStaleStaging(donnees string) {
	entrees, err := os.ReadDir(donnees)
	if err != nil {
		return
	}
	for _, e := range entrees {
		if strings.HasPrefix(e.Name(), prefixeCopieRotation) && e.IsDir() {
			os.RemoveAll(filepath.Join(donnees, e.Name()))
		}
	}
}

// preparerCopie builds into copie the data folder re-sealed by nouveau:
// the database first, then the files of noms, and reads all of it back.
func preparerCopie(ctx context.Context, cfg app.Config, copie string, noms []string, ancien, nouveau *chiffrement.Trousseau, r *RotationReport) error {
	src, err := sql.Open("sqlite3", dsn(filepath.Join(cfg.Donnees, entreeBase)))
	if err != nil {
		return err
	}
	src.SetMaxOpenConns(1)
	err = copierBase(ctx, src, filepath.Join(copie, entreeBase))
	src.Close()
	if err != nil {
		return err
	}
	if err := reemballerBase(ctx, filepath.Join(copie, entreeBase), ancien, nouveau, r); err != nil {
		return err
	}
	for _, nom := range noms {
		if nom == entreeBase || strings.HasPrefix(nom, entreeBase+"-") {
			continue // the database and its journal: copied above
		}
		if err := copierArbre(ctx, cfg.Donnees, copie, nom, ancien, nouveau, r); err != nil {
			return err
		}
	}
	return verifierBase(ctx, filepath.Join(copie, entreeBase), ancien, nouveau, r)
}

// colonnes returns the columns of every table of the database.
func colonnes(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([][2]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var l [][2]string
	for _, t := range tables {
		rows, err := q.QueryContext(ctx, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, t)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return nil, err
			}
			l = append(l, [2]string{t, c})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// valeurScellee is a value of a column that starts like an RLV1 object.
type valeurScellee struct {
	rowid int64
	b     []byte
}

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// valeursRLV1 returns the values of column c of table t that start with
// the RLV1 marker.
func valeursRLV1(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, t, c string) ([]valeurScellee, error) {
	rows, err := q.QueryContext(ctx, `SELECT rowid, CAST(`+ident(c)+` AS BLOB) FROM `+ident(t)+
		` WHERE substr(CAST(`+ident(c)+` AS BLOB), 1, 4) = ?`, []byte("RLV1"))
	if err != nil {
		return nil, fmt.Errorf("%s.%s: %w", t, c, err)
	}
	defer rows.Close()
	var l []valeurScellee
	for rows.Next() {
		var v valeurScellee
		if err := rows.Scan(&v.rowid, &v.b); err != nil {
			return nil, err
		}
		l = append(l, v)
	}
	return l, rows.Err()
}

// reemballerBase rewraps, in one transaction, every value of the database
// at chemin sealed by ancien, whatever its table, then reseals the
// publishing keys.
func reemballerBase(ctx context.Context, chemin string, ancien, nouveau *chiffrement.Trousseau, r *RotationReport) error {
	db, err := sql.Open("sqlite3", dsn(chemin))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cols, err := colonnes(ctx, tx)
	if err != nil {
		return err
	}
	for _, tc := range cols {
		valeurs, err := valeursRLV1(ctx, tx, tc[0], tc[1])
		if err != nil {
			return err
		}
		for _, v := range valeurs {
			lieu := fmt.Sprintf("%s.%s #%d", tc[0], tc[1], v.rowid)
			switch {
			case ancien.Possede(v.b):
			case chiffrement.EstScelle(v.b):
				r.OtherKey = append(r.OtherKey, lieu)
				continue
			default:
				continue // text that merely starts like a header
			}
			entete, err := ancien.Reemballer(v.b[:chiffrement.TailleEntete], nouveau)
			if err != nil {
				return fmt.Errorf("%s: %w", lieu, err)
			}
			neuf := append(entete, v.b[chiffrement.TailleEntete:]...)
			if _, err := nouveau.Ouvrir(neuf); err != nil {
				if _, avant := ancien.Ouvrir(v.b); avant == nil {
					return fmt.Errorf("%s: unreadable once rewrapped: %w", lieu, err)
				}
				r.Unreadable = append(r.Unreadable, lieu)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE `+ident(tc[0])+` SET `+ident(tc[1])+` = ? WHERE rowid = ?`, neuf, v.rowid); err != nil {
				return fmt.Errorf("%s: %w", lieu, err)
			}
			r.Values[tc[0]+"."+tc[1]]++
		}
	}
	if r.PublishingKeys, err = publication.ReemballerCles(ctx, tx, ancien, nouveau); err != nil {
		return fmt.Errorf("publishing keys: %w", err)
	}
	return tx.Commit()
}

// verifierBase reads the copied database back with nouveau: witness,
// every sealed value, publishing keys, integrity; nothing may be left
// sealed by ancien.
func verifierBase(ctx context.Context, chemin string, ancien, nouveau *chiffrement.Trousseau, r *RotationReport) error {
	db, err := sql.Open("sqlite3", dsn(chemin))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := verifierIntegrite(ctx, db); err != nil {
		return err
	}
	var temoin []byte
	if err := db.QueryRowContext(ctx, `SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin); err != nil {
		return fmt.Errorf("master key witness: %w", err)
	}
	if err := nouveau.VerifierTemoin(temoin); err != nil {
		return fmt.Errorf("master key witness: %w", err)
	}
	illisibles := map[string]bool{}
	for _, l := range r.Unreadable {
		illisibles[l] = true
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cols, err := colonnes(ctx, tx)
	if err != nil {
		return err
	}
	for _, tc := range cols {
		valeurs, err := valeursRLV1(ctx, tx, tc[0], tc[1])
		if err != nil {
			return err
		}
		for _, v := range valeurs {
			lieu := fmt.Sprintf("%s.%s #%d", tc[0], tc[1], v.rowid)
			switch {
			case ancien.Possede(v.b):
				return fmt.Errorf("%s: still sealed by the old master key", lieu)
			case !nouveau.Possede(v.b):
				continue
			}
			if _, err := nouveau.Ouvrir(v.b); err != nil && !illisibles[lieu] {
				return fmt.Errorf("%s: unreadable with the new master key: %w", lieu, err)
			}
		}
	}
	if _, err := publication.VerifierCles(ctx, tx, nouveau); err != nil {
		return fmt.Errorf("publishing keys: %w", err)
	}
	return nil
}

// copierArbre copies the entry nom of donnees into copie: folders and
// links as they are, files through copierFichier. A folder gets its mode
// once filled.
func copierArbre(ctx context.Context, donnees, copie, nom string, ancien, nouveau *chiffrement.Trousseau, r *RotationReport) error {
	type dossier struct {
		chemin string
		mode   fs.FileMode
	}
	var dossiers []dossier
	err := filepath.WalkDir(filepath.Join(donnees, nom), func(chemin string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(donnees, chemin)
		if err != nil {
			return err
		}
		dest := filepath.Join(copie, rel)
		info, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			dossiers = append(dossiers, dossier{dest, info.Mode().Perm()})
			return os.Mkdir(dest, 0o700)
		case e.Type()&fs.ModeSymlink != 0:
			cible, err := os.Readlink(chemin)
			if err != nil {
				return err
			}
			return os.Symlink(cible, dest)
		case !e.Type().IsRegular():
			r.Skipped = append(r.Skipped, filepath.ToSlash(rel))
			return nil
		}
		return copierFichier(chemin, dest, filepath.ToSlash(rel), info, ancien, nouveau, r)
	})
	if err != nil {
		return err
	}
	for i := len(dossiers) - 1; i >= 0; i-- {
		if err := os.Chmod(dossiers[i].chemin, dossiers[i].mode); err != nil {
			return err
		}
	}
	return nil
}

// copierFichier copies src to dest, its RLV1 header rewrapped if ancien
// sealed it, then reads the rewrapped copy back with nouveau.
func copierFichier(src, dest, rel string, info fs.FileInfo, ancien, nouveau *chiffrement.Trousseau, r *RotationReport) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	entete := make([]byte, chiffrement.TailleEntete)
	n, err := io.ReadFull(in, entete)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return fmt.Errorf("%s: %w", rel, err)
	}
	entete = entete[:n]
	reemballe := false
	switch {
	case ancien.Possede(entete):
		if entete, err = ancien.Reemballer(entete, nouveau); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		reemballe = true
	case chiffrement.EstScelle(entete) && !nouveau.Possede(entete):
		r.OtherKey = append(r.OtherKey, rel)
	}
	if _, err := out.Write(entete); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	os.Chtimes(dest, info.ModTime(), info.ModTime())
	if !reemballe {
		r.Copied++
		return nil
	}
	r.Files++
	if err := relire(dest, nouveau); err != nil {
		if relire(src, ancien) == nil {
			return fmt.Errorf("%s: unreadable once rewrapped: %w", rel, err)
		}
		r.Unreadable = append(r.Unreadable, rel)
	}
	return nil
}

// relire decrypts the file at chemin with cles, to the end.
func relire(chemin string, cles *chiffrement.Trousseau) error {
	f, err := os.Open(chemin)
	if err != nil {
		return err
	}
	defer f.Close()
	l, err := cles.Lecteur(f)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, l)
	return err
}

// basculer finishes the rotation of marker m: the current data are moved
// aside, the copy moved into place, the change journalled, the marker
// removed. Each step can be run again after a crash.
func basculer(ctx context.Context, cfg app.Config, m marqueurRotation, exclus []string) error {
	if m.phase == phaseMiseDeCote {
		noms, err := aDeplacer(cfg, exclus)
		if err != nil {
			return err
		}
		for _, nom := range noms {
			dest := filepath.Join(m.precedent, nom)
			if _, err := os.Lstat(dest); err == nil {
				return fmt.Errorf("%w: %s already exists", ErrRotationInterrupted, dest)
			}
			if err := os.Rename(filepath.Join(cfg.Donnees, nom), dest); err != nil {
				return fmt.Errorf("setting %s aside in %s: %w", nom, m.precedent, err)
			}
		}
		m.phase = phaseInstall
		if err := ecrireMarqueurRotation(cfg.Donnees, m); err != nil {
			return fmt.Errorf("rotation marker: %w", err)
		}
		if err := afterRotationStep(stepSetAside); err != nil {
			return err
		}
	}
	entrees, err := os.ReadDir(m.copie)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entrees {
		if err := os.Rename(filepath.Join(m.copie, e.Name()), filepath.Join(cfg.Donnees, e.Name())); err != nil {
			return err
		}
	}
	if err := os.Remove(m.copie); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncDir(cfg.Donnees); err != nil {
		return err
	}
	if err := afterRotationStep(stepInstalled); err != nil {
		return err
	}
	db, err := store.Ouvrir(ctx, filepath.Join(cfg.Donnees, entreeBase))
	if err != nil {
		return fmt.Errorf("rotated database: %w", err)
	}
	err = journal.Ecrire(ctx, db, LigneDeCommande.ID, LigneDeCommande.Nom, nil, "journal.master_key_rotated", filepath.Base(m.precedent))
	db.Close()
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(cfg.Donnees, RotationMarker)); err != nil {
		return fmt.Errorf("rotation marker: %w", err)
	}
	return syncDir(cfg.Donnees)
}
