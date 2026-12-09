// Package storetest fournit aux tests la base témoin 0.6.1
// (scripts/base-061.sh) : schéma d'un hub 0.6.1 et données neutres,
// rangés dans internal/store/testdata, sur lesquels chaque migration et
// chaque conversion de la 0.7 est testée. Il n'importe pas store : les
// tests du paquet store s'en servent aussi.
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
	// DerniereMigration061 est la dernière migration du hub 0.6.1.
	DerniereMigration061 = "635_depots_type.sql"
	// DateMigrations061 est la date d'application écrite par le script.
	DateMigrations061 = 1796083200
)

// dossierStore rend le dossier du paquet store (parent de storetest),
// d'après l'emplacement de ce fichier : les tests tournent depuis les
// sources.
func dossierStore() string {
	_, fichier, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(fichier))
}

// SQL061 est le chemin du script de la base témoin.
func SQL061() string { return filepath.Join(dossierStore(), "testdata", "base-0.6.1.sql") }

// Donnees061 est le dossier des données de la base témoin (configs/,
// cle-test.txt).
func Donnees061() string { return filepath.Join(dossierStore(), "testdata", "donnees-0.6.1") }

// Charger écrit la base témoin dans t.TempDir(), sans appliquer de
// migration, et y copie les fichiers de données (configs/<id>.rlv) ; rend
// le chemin de la base et le dossier de données. La clé de test reste dans
// testdata.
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

// Migrations rend les noms des migrations du paquet store
// (internal/store/migrations/*.sql), par ordre lexical.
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

// Limiter note appliquées, dans la base de chemin (base témoin, ou base
// neuve : le fichier est créé), les migrations
// postérieures à version : la prochaine ouverture par store.Ouvrir
// n'applique que celles jusqu'à version comprise. Sert au test d'une
// migration dont les suivantes changent les mêmes tables.
func Limiter(t testing.TB, chemin, version string) {
	t.Helper()
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer brute.Close()
	// Base neuve : la table de suivi n'existe pas encore (même schéma que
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

// Construire crée au chemin donné une base neuve au schéma de version :
// les migrations jusqu'à version comprise y sont appliquées et suivies
// comme par store.Ouvrir, les suivantes ne le sont pas ; la prochaine
// ouverture par store.Ouvrir les applique. Sert au test d'une migration
// sur des lignes écrites au schéma précédent.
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

// CleBrute rend la clé maîtresse de test de la base témoin (pour
// app.Config.Cle).
func CleBrute(t testing.TB) []byte {
	t.Helper()
	cle, _, err := chiffrement.ChargerCle("", filepath.Join(Donnees061(), "cle-test.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return cle
}

// Cle rend le trousseau de la clé de test de la base témoin.
func Cle(t testing.TB) *chiffrement.Trousseau {
	t.Helper()
	tr, err := chiffrement.NouveauTrousseau(CleBrute(t))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}
