// Package store ouvre la base SQLite du hub et applique les migrations
// embarquées.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"sort"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Ouvrir ouvre (ou crée) la base au chemin donné, en WAL, clés étrangères
// actives, attente de verrou de 5 s, une seule connexion, puis applique
// par ordre lexical les migrations pas encore suivies dans schema_migrations.
func Ouvrir(ctx context.Context, chemin string) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(on)")
	q.Add("_pragma", "journal_mode(wal)")
	dsn := (&url.URL{Scheme: "file", OmitHost: true, Path: chemin, RawQuery: q.Encode()}).String()

	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrer(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrer(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version     TEXT PRIMARY KEY,
		appliquee_le INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("store: schema_migrations : %w", err)
	}
	noms, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(noms)
	for _, nom := range noms {
		version := nom[len("migrations/"):]
		if err := appliquer(ctx, db, nom, version); err != nil {
			return fmt.Errorf("store: migration %s : %w", version, err)
		}
	}
	return nil
}

func appliquer(ctx context.Context, db *sql.DB, nom, version string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var deja int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&deja); err != nil {
		return err
	}
	if deja > 0 {
		return nil
	}
	sqlMigration, err := migrations.ReadFile(nom)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, string(sqlMigration)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, appliquee_le) VALUES (?, ?)`, version, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// HashJeton rend le SHA-256 hexadécimal d'un jeton (session, agent, code
// d'appairage) : seul ce hash est stocké en base.
func HashJeton(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// requeteur est une base ou une transaction.
type requeteur interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// SiteParDefaut rend l'identifiant du site par défaut (migration 800) ;
// sql.ErrNoRows si le hub n'est pas encore installé.
func SiteParDefaut(ctx context.Context, q requeteur) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM sites WHERE par_defaut = 1`).Scan(&id)
	return id, err
}

// CreerSiteParDefaut crée le site par défaut, nommé nom (« nom 2 »… si un
// site porte déjà ce nom), s'il n'existe pas ; rend son identifiant.
func CreerSiteParDefaut(ctx context.Context, q requeteur, nom string) (int64, error) {
	if id, err := SiteParDefaut(ctx, q); !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	for i := 1; i <= 1000; i++ {
		candidat := nom
		if i > 1 {
			candidat = fmt.Sprintf("%s %d", nom, i)
		}
		var pris bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sites WHERE nom = ? COLLATE NOCASE)`, candidat).Scan(&pris); err != nil {
			return 0, err
		}
		if pris {
			continue
		}
		res, err := q.ExecContext(ctx, `INSERT INTO sites (nom, adresse, contact, notes, cree_le, par_defaut) VALUES (?, '', '', '', ?, 1)`,
			candidat, time.Now().Unix())
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	return 0, fmt.Errorf("store: aucun nom libre pour le site par défaut %q", nom)
}

// LireReglage lit une ligne de la table reglages. Une clé absente rend
// nil, false, nil. Une valeur chiffrée est rendue scellée, telle quelle.
func LireReglage(ctx context.Context, db *sql.DB, cle string) (valeur []byte, chiffre bool, err error) {
	err = db.QueryRowContext(ctx, `SELECT valeur, chiffre FROM reglages WHERE cle = ?`, cle).Scan(&valeur, &chiffre)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return valeur, chiffre, nil
}
