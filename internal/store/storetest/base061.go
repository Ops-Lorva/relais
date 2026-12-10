// Package storetest provides the tests with the reference 0.6.1 database
// (scripts/base-061.sh): schema of a 0.6.1 hub and neutral data, stored
// in internal/store/testdata, on which each migration and each conversion
// of 0.7 is tested. It does not import store: the store package's tests
// use it too.
package storetest

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"

	"github.com/Ops-Lorva/relais/internal/chiffrement"
)

const (
	// DerniereMigration061 is the last migration of hub 0.6.1.
	DerniereMigration061 = "635_depots_type.sql"
	// DateMigrations061 is the application date written by the script.
	DateMigrations061 = 1796083200
)

// dossierStore returns the folder of the store package (parent of
// storetest), from the location of this file: the tests run from the
// sources.
func dossierStore() string {
	_, fichier, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(fichier))
}

// SQL061 is the path of the reference database's script.
func SQL061() string { return filepath.Join(dossierStore(), "testdata", "base-0.6.1.sql") }

// Donnees061 is the data folder of the reference database (configs/,
// cle-test.txt).
func Donnees061() string { return filepath.Join(dossierStore(), "testdata", "donnees-0.6.1") }

// Charger writes the reference database into t.TempDir(), without
// applying any migration, and copies the data files into it
// (configs/<id>.rlv); returns the path of the database and the data
// folder. The test key stays in testdata.
func Charger(t testing.TB) (chemin, dossier string) {
	t.Helper()
	dossier = t.TempDir()
	chemin = filepath.Join(dossier, "relais.db")
	script, err := os.ReadFile(SQL061())
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(script)); err != nil {
		db.Close()
		t.Fatalf("%s : %v", SQL061(), err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dossier, "configs"), os.DirFS(filepath.Join(Donnees061(), "configs"))); err != nil {
		t.Fatal(err)
	}
	return chemin, dossier
}

// Migrations returns the names of the store package's migrations
// (internal/store/migrations/*.sql), in lexical order.
func Migrations(t testing.TB) []string {
	t.Helper()
	l, err := filepath.Glob(filepath.Join(dossierStore(), "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	noms := make([]string, len(l))
	for i, c := range l {
		noms[i] = filepath.Base(c)
	}
	sort.Strings(noms)
	return noms
}

// Limiter records as applied, in the database at chemin (reference
// database, or fresh database: the file is created), the migrations
// later than version: the next open through store.Ouvrir only applies
// those up to version inclusive. Used to test a migration whose
// successors change the same tables.
func Limiter(t testing.TB, chemin, version string) {
	t.Helper()
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer brute.Close()
	// Fresh database: the tracking table does not exist yet (same schema as
	// store.migrer).
	if _, err := brute.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version     TEXT PRIMARY KEY,
		appliquee_le INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	for _, v := range Migrations(t) {
		if strings.Compare(v, version) > 0 {
			if _, err := brute.Exec(`INSERT OR IGNORE INTO schema_migrations (version, appliquee_le) VALUES (?, 0)`, v); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Construire creates at the given path a fresh database with the schema
// of version: the migrations up to version inclusive are applied and
// tracked there as by store.Ouvrir, the following ones are not; the next
// open through store.Ouvrir applies them. Used to test a migration on
// rows written with the previous schema.
func Construire(t testing.TB, chemin, version string) {
	t.Helper()
	brute, err := sql.Open("sqlite3", "file:"+chemin+"?_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	defer brute.Close()
	if _, err := brute.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version     TEXT PRIMARY KEY,
		appliquee_le INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	for _, v := range Migrations(t) {
		if strings.Compare(v, version) > 0 {
			break
		}
		script, err := os.ReadFile(filepath.Join(dossierStore(), "migrations", v))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := brute.Exec(string(script)); err != nil {
			t.Fatalf("%s : %v", v, err)
		}
		if _, err := brute.Exec(`INSERT INTO schema_migrations (version, appliquee_le) VALUES (?, 1)`, v); err != nil {
			t.Fatal(err)
		}
	}
}

// CleBrute returns the test master key of the reference database (for
// app.Config.Cle).
func CleBrute(t testing.TB) []byte {
	t.Helper()
	cle, _, err := chiffrement.ChargerCle("", filepath.Join(Donnees061(), "cle-test.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return cle
}

// Cle returns the keyring of the reference database's test key.
func Cle(t testing.TB) *chiffrement.Trousseau {
	t.Helper()
	tr, err := chiffrement.NouveauTrousseau(CleBrute(t))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}
