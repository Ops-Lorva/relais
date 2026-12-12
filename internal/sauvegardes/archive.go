package sauvegardes

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// Folders of the data folder that do not go into the archive: the
// extractions of the sources are redone by a synchronisation (see the
// package documentation).
var dossiersExclus = []string{"sources/extraits", "sources/travail", "oui"}

// horloge gives the archives' time; replaced by the tests.
var horloge = time.Now

// avantEcriture is called between taking the sums and writing the
// archive; replaced by the tests.
var avantEcriture = func() {}

// apresEcriture is called with the archive's path once it carries its
// name, before it is read back; replaced by the tests.
var apresEcriture = func(string) {}

// fichier is a file to archive.
type fichier struct {
	source string // path on disk
	Entree
}

// Creer produces a complete archive in the backup folder, then applies
// the retention. A single backup at a time (ErrEnCours). A failure is
// logged and published (hub.sauvegarde_echec).
func Creer(ctx context.Context, d *app.Deps, acteur Acteur) (Archive, error) {
	dossier := d.Cfg.Sauvegardes
	if err := os.MkdirAll(dossier, 0o700); err != nil {
		return Archive{}, echec(ctx, d, acteur, err)
	}
	liberer, err := verrouiller(filepath.Join(dossier, fichierVerrou))
	if err != nil {
		if errors.Is(err, ErrEnCours) {
			return Archive{}, err
		}
		return Archive{}, echec(ctx, d, acteur, err)
	}
	defer liberer()

	a, err := creer(ctx, d)
	if err != nil {
		return Archive{}, echec(ctx, d, acteur, err)
	}
	acteur.ecrire(ctx, d, "journal.backup_created", a.Nom)
	r, err := LireReglages(ctx, d)
	if err != nil {
		log.Printf("sauvegardes: réglages : %v", err)
		return a, nil
	}
	retires, err := retenir(dossier, r.Garder)
	if err != nil {
		log.Printf("sauvegardes: rétention : %v", err)
	}
	for _, nom := range retires {
		acteur.ecrire(ctx, d, "journal.backup_removed", nom)
	}
	if len(retires) > 0 {
		d.Evenements.Publier(evenements.Evenement{Type: evenements.HubSauvegardeRetention, Quand: time.Now(), ActeurID: acteur.ID, Acteur: acteur.Nom,
			Detail: map[string]string{"motif": "rotation", "garder": strconv.Itoa(r.Garder), "retirees": strconv.Itoa(len(retires))}})
	}
	return a, nil
}

// verifierArchive reads the archive at chemin back with the checks of a
// restore: manifest, master key fingerprint, entries, size and sum of
// each, integrity of the database (copied to temp, removed after).
func verifierArchive(ctx context.Context, chemin string, cles *chiffrement.Trousseau, temp string) error {
	z, err := zip.OpenReader(chemin)
	if err != nil {
		return err
	}
	defer z.Close()
	m, err := lireManifeste(&z.Reader, "")
	if err != nil {
		return err
	}
	if m.EmpreinteCle != EmpreinteCle(cles) {
		return ErrAutreCle
	}
	if err := verifierEntrees(m); err != nil {
		return err
	}
	for _, e := range m.Entrees {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := fichierDe(&z.Reader, e.Chemin)
		if f == nil {
			return fmt.Errorf("%s : au manifeste, absente de l'archive", e.Chemin)
		}
		if e.Chemin == entreeBase {
			defer os.Remove(temp) // this call's copy only
			if err := extraireEntree(f, e, temp, ""); err != nil {
				return err
			}
			continue
		}
		src, err := ouvrirEntree(f, "")
		if err != nil {
			return err
		}
		err = copierEntree(src, e, io.Discard)
		src.Close()
		if err != nil {
			return err
		}
	}
	db, err := sql.Open("sqlite3", dsn(temp))
	if err != nil {
		return err
	}
	defer db.Close()
	return verifierIntegrite(ctx, db)
}

// echec logs and publishes a backup's failure, and returns err.
func echec(ctx context.Context, d *app.Deps, acteur Acteur, err error) error {
	log.Printf("sauvegardes: échec : %v", err)
	acteur.ecrire(ctx, d, "journal.backup_failed", err.Error())
	d.Evenements.Publier(evenements.Evenement{Type: evenements.HubSauvegardeEchec, ActeurID: acteur.ID, Acteur: acteur.Nom,
		Detail: map[string]string{"erreur": err.Error()}})
	return err
}

func creer(ctx context.Context, d *app.Deps) (Archive, error) {
	dossier := d.Cfg.Sauvegardes
	quand := horloge().UTC().Truncate(time.Second)
	nom := nomArchive(app.Version, quand)
	final := filepath.Join(dossier, nom)
	if _, err := os.Lstat(final); err == nil {
		// Two backups in the same second (the lock is held): the second one
		// takes the next second.
		time.Sleep(time.Until(quand.Add(time.Second)))
		quand = quand.Add(time.Second)
		nom = nomArchive(app.Version, quand)
		final = filepath.Join(dossier, nom)
		if _, err := os.Lstat(final); err == nil {
			return Archive{}, fmt.Errorf("%s existe déjà", nom)
		}
	}

	// 1. The database, by VACUUM INTO: never a copy of the file.
	copie := filepath.Join(dossier, ".relais-"+quand.Format("20060102-150405")+".db")
	defer os.Remove(copie) // temporary copy for this call only
	if err := copierBase(ctx, d.DB, copie); err != nil {
		return Archive{}, err
	}
	migrations, err := listerMigrations(ctx, d.DB)
	if err != nil {
		return Archive{}, err
	}

	// 2. The files, and their sums before writing: the manifest comes first
	// in the archive.
	fichiers := []fichier{{source: copie, Entree: Entree{Chemin: entreeBase}}}
	donnees, err := collecter(d)
	if err != nil {
		return Archive{}, err
	}
	fichiers = append(fichiers, donnees...)
	m := Manifeste{Marqueur: Marqueur, Format: FormatVersion, VersionHub: app.Version, Migrations: migrations,
		CreeLe: quand.Format(time.RFC3339), EmpreinteCle: EmpreinteCle(d.Cles)}
	for i := range fichiers {
		if err := ctx.Err(); err != nil {
			return Archive{}, err
		}
		if err := sommer(&fichiers[i]); err != nil {
			return Archive{}, err
		}
		m.Entrees = append(m.Entrees, fichiers[i].Entree)
	}
	avantEcriture()

	// 3. The archive, written under a .incomplet name renamed at the end: a
	// half-written archive never carries a valid name.
	enCours := final + suffixeEchec
	if err := ecrireArchive(ctx, enCours, m, fichiers); err != nil {
		return Archive{}, err
	}
	if err := os.Rename(enCours, final); err != nil {
		return Archive{}, err
	}
	synchroniserDossier(dossier)
	apresEcriture(final)
	// Read back as a restore would: a disk that lies is caught now, not
	// on the day the archive is needed. A damaged archive loses its name,
	// so the retention never trades a good one for it.
	if err := verifierArchive(ctx, final, d.Cles, filepath.Join(dossier, ".relecture-"+quand.Format("20060102-150405")+".db")); err != nil {
		if rerr := os.Rename(final, enCours); rerr != nil {
			log.Printf("sauvegardes: %s: %v", nom, rerr)
		}
		return Archive{}, fmt.Errorf("relecture de %s : %w", nom, err)
	}
	info, err := os.Stat(final)
	if err != nil {
		return Archive{}, err
	}
	return Archive{Nom: nom, Taille: info.Size(), CreeLe: quand, VersionHub: app.Version}, nil
}

// copierBase copies the database into dest by VACUUM INTO, switches it to
// classic journal mode (a single file) and checks its integrity.
func copierBase(ctx context.Context, db *sql.DB, dest string) error {
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dest); err != nil {
		return fmt.Errorf("copie de la base : %w", err)
	}
	c, err := sql.Open("sqlite3", dsn(dest))
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetMaxOpenConns(1)
	if _, err := c.ExecContext(ctx, `PRAGMA journal_mode = DELETE`); err != nil {
		return fmt.Errorf("copie de la base : %w", err)
	}
	return verifierIntegrite(ctx, c)
}

// verifierIntegrite runs PRAGMA integrity_check.
func verifierIntegrite(ctx context.Context, db *sql.DB) error {
	var r string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&r); err != nil {
		return fmt.Errorf("integrity_check : %w", err)
	}
	if r != "ok" {
		return fmt.Errorf("integrity_check : %s", r)
	}
	return nil
}

// listerMigrations returns the migrations applied to the database.
func listerMigrations(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		l = append(l, v)
	}
	return l, rows.Err()
}

// collecter returns the regular files of the data folder to archive,
// under data/: neither the database, nor hidden files, nor excluded
// folders, nor states set aside, nor the master key file, nor the backup
// folder if it is inside. Symbolic links are not followed.
func collecter(d *app.Deps) ([]fichier, error) {
	racine := d.Cfg.Donnees
	cle, _ := filepath.Abs(d.Cfg.FichierCle)
	sauvegardes, _ := filepath.Abs(d.Cfg.Sauvegardes)
	var l []fichier
	err := filepath.WalkDir(racine, func(chemin string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if chemin == racine {
			return nil
		}
		rel, err := filepath.Rel(racine, chemin)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		abs, _ := filepath.Abs(chemin)
		if exclu(e.Name(), !strings.Contains(rel, "/")) || (d.Cfg.FichierCle != "" && abs == cle) || abs == sauvegardes {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			for _, x := range dossiersExclus {
				if rel == x {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !e.Type().IsRegular() {
			return nil
		}
		l = append(l, fichier{source: chemin, Entree: Entree{Chemin: prefixeDonnees + rel}})
		return nil
	})
	return l, err
}

// sommer takes the size and the SHA-256 sum of f.
func sommer(f *fichier) error {
	src, err := os.Open(f.source)
	if err != nil {
		return err
	}
	defer src.Close()
	h := sha256.New()
	n, err := io.Copy(h, src)
	if err != nil {
		return fmt.Errorf("%s : %w", f.Chemin, err)
	}
	f.Taille, f.SHA256 = n, hex.EncodeToString(h.Sum(nil))
	return nil
}

// ecrireArchive writes the archive: the manifest, then each file, whose
// size and sum must remain those of the manifest.
func ecrireArchive(ctx context.Context, chemin string, m Manifeste, fichiers []fichier) error {
	sortie, err := os.OpenFile(chemin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer sortie.Close()
	z := zip.NewWriter(sortie)
	manifeste, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	modifie := horloge()
	w, err := z.CreateHeader(&zip.FileHeader{Name: entreeManifeste, Method: zip.Deflate, Modified: modifie})
	if err != nil {
		return err
	}
	if _, err := w.Write(manifeste); err != nil {
		return err
	}
	for _, f := range fichiers {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ajouter(z, f, modifie); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := sortie.Sync(); err != nil {
		return err
	}
	return sortie.Close()
}

// ajouter copies f into the archive while checking it has not changed
// since its sum was taken (a recording in progress only grows: only its
// first bytes, summed, are copied).
func ajouter(z *zip.Writer, f fichier, modifie time.Time) error {
	src, err := os.Open(f.source)
	if err != nil {
		return err
	}
	defer src.Close()
	w, err := z.CreateHeader(&zip.FileHeader{Name: f.Chemin, Method: zip.Deflate, Modified: modifie})
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(src, f.Taille))
	if err != nil {
		return fmt.Errorf("%s : %w", f.Chemin, err)
	}
	if n != f.Taille || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("%s a changé pendant la sauvegarde", f.Chemin)
	}
	return nil
}

// synchroniserDossier makes a rename in dossier durable.
func synchroniserDossier(dossier string) {
	if f, err := os.Open(dossier); err == nil {
		f.Sync()
		f.Close()
	}
}

// dsn returns the SQLite DSN of a file.
func dsn(chemin string) string {
	return (&url.URL{Scheme: "file", OmitHost: true, Path: chemin}).String()
}
