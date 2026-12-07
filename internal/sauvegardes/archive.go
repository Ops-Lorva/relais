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
	"strings"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// Dossiers du dossier de données qui ne partent pas dans l'archive : les
// extractions des sources se refont par une synchronisation (voir la
// documentation du paquet).
var dossiersExclus = []string{"sources/extraits", "sources/travail", "oui"}

// horloge donne l'heure des archives ; remplacée par les tests.
var horloge = time.Now

// avantEcriture est appelée entre la prise des sommes et l'écriture de
// l'archive ; remplacée par les tests.
var avantEcriture = func() {}

// fichier est un fichier à archiver.
type fichier struct {
	source string // chemin sur le disque
	Entree
}

// Creer produit une archive complète dans le dossier de sauvegarde, puis
// applique la rétention. Une seule sauvegarde à la fois (ErrEnCours). Un
// échec est journalisé et publié (hub.sauvegarde_echec).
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
	return a, nil
}

// echec journalise et publie l'échec d'une sauvegarde, et rend err.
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
		// Deux sauvegardes dans la même seconde (le verrou est tenu) :
		// la seconde prend la seconde suivante.
		time.Sleep(time.Until(quand.Add(time.Second)))
		quand = quand.Add(time.Second)
		nom = nomArchive(app.Version, quand)
		final = filepath.Join(dossier, nom)
		if _, err := os.Lstat(final); err == nil {
			return Archive{}, fmt.Errorf("%s existe déjà", nom)
		}
	}

	// 1. La base, par VACUUM INTO : jamais une copie du fichier.
	copie := filepath.Join(dossier, ".relais-"+quand.Format("20060102-150405")+".db")
	defer os.Remove(copie) // copie temporaire de ce seul appel
	if err := copierBase(ctx, d.DB, copie); err != nil {
		return Archive{}, err
	}
	migrations, err := listerMigrations(ctx, d.DB)
	if err != nil {
		return Archive{}, err
	}

	// 2. Les fichiers, et leurs sommes avant écriture : le manifeste vient
	// en tête de l'archive.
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

	// 3. L'archive, écrite sous un nom .incomplet renommé à la fin : une
	// archive à moitié écrite ne porte jamais un nom valide.
	enCours := final + suffixeEchec
	if err := ecrireArchive(ctx, enCours, m, fichiers); err != nil {
		return Archive{}, err
	}
	if err := os.Rename(enCours, final); err != nil {
		return Archive{}, err
	}
	synchroniserDossier(dossier)
	info, err := os.Stat(final)
	if err != nil {
		return Archive{}, err
	}
	return Archive{Nom: nom, Taille: info.Size(), CreeLe: quand, VersionHub: app.Version}, nil
}

// copierBase copie la base dans dest par VACUUM INTO, la passe en journal
// classique (un seul fichier) et vérifie son intégrité.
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

// verifierIntegrite lance PRAGMA integrity_check.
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

// listerMigrations rend les migrations appliquées à la base.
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

// collecter rend les fichiers ordinaires du dossier de données à
// archiver, sous data/ : ni la base, ni les fichiers cachés, ni les
// dossiers exclus, ni les états mis de côté, ni le fichier de la clé
// maîtresse, ni le dossier de sauvegarde s'il s'y trouve. Les liens
// symboliques ne sont pas suivis.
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

// sommer prend la taille et la somme SHA-256 de f.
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

// ecrireArchive écrit l'archive : le manifeste, puis chaque fichier, dont
// la taille et la somme doivent rester celles du manifeste.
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

// ajouter copie f dans l'archive en vérifiant qu'il n'a pas changé depuis
// la prise de sa somme (un enregistrement en cours ne fait que grandir :
// seuls ses premiers octets, sommés, sont copiés).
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

// synchroniserDossier rend durable un renommage dans dossier.
func synchroniserDossier(dossier string) {
	if f, err := os.Open(dossier); err == nil {
		f.Sync()
		f.Close()
	}
}

// dsn rend le DSN SQLite d'un fichier.
func dsn(chemin string) string {
	return (&url.URL{Scheme: "file", OmitHost: true, Path: chemin}).String()
}
