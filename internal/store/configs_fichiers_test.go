package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/chiffrement"
)

// TestMigration720SurBase061: migration 720 renames configs to
// archive_configs without losing a row or a file, and creates the mapping
// table configs_fichiers, empty (the conversion is done in Go at startup,
// configs.Convertir).
func TestMigration720SurBase061(t *testing.T) {
	chemin, dossier := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avant, colonnes := instantane(t, brute)
	brute.Close()

	db := ouvrirJusqua(t, chemin, "720_configs_fichiers.sql")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '720_configs_fichiers.sql'`); n != 1 {
		t.Fatalf("720 appliquée %d fois", n)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'configs'`); n != 0 {
		t.Fatal("la table configs existe encore")
	}
	// Same rows, same columns, under the new name.
	if got := contenu(t, db, "archive_configs", colonnes["configs"]); got != avant["configs"] || got == "" {
		t.Errorf("archive_configs :\navant %s\naprès %s", avant["configs"], got)
	}
	apres, _ := instantane(t, db)
	for table, cols := range colonnes {
		if table == "configs" {
			continue
		}
		if _, ok := apres[table]; !ok {
			continue // renamed by an earlier migration, checked by its test
		}
		got := contenu(t, db, table, cols)
		if table == "schema_migrations" && strings.HasPrefix(got, avant[table]) {
			continue
		}
		if got != avant[table] {
			t.Errorf("table %s changée :\navant %s\naprès %s", table, avant[table], got)
		}
	}
	// The encrypted files stay in place and can be read.
	cles := cleBase061(t)
	rows, err := db.Query(`SELECT id, chemin FROM archive_configs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		var id int64
		var c string
		if err := rows.Scan(&id, &c); err != nil {
			t.Fatal(err)
		}
		if _, err := lireScelle(cles, dossier, c); err != nil {
			t.Errorf("configuration %d : %v", id, err)
		}
		n++
	}
	rows.Close()
	if n != 6 {
		t.Fatalf("%d configurations archivées, 6 attendues", n)
	}

	if n := compter(t, db, `SELECT COUNT(*) FROM configs_fichiers`); n != 0 {
		t.Errorf("configs_fichiers : %d lignes", n)
	}
	for _, q := range []string{
		`INSERT INTO configs_fichiers (config_id, fichier_id, converti_le) VALUES (1, 1, 1)`,
		`INSERT INTO configs_fichiers (config_id, fichier_id, converti_le) VALUES (2, NULL, 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO configs_fichiers (config_id, fichier_id, converti_le) VALUES (1, 2, 2)`,  // a single mapping
		`INSERT INTO configs_fichiers (config_id, fichier_id, converti_le) VALUES (3, 99, 2)`, // unknown file
		`INSERT INTO configs_fichiers (config_id, fichier_id, converti_le) VALUES (99, 1, 2)`, // unknown configuration
		`INSERT INTO configs_fichiers (config_id, fichier_id) VALUES (4, 1)`,
	} {
		if _, err := db.Exec(q); err == nil {
			t.Errorf("accepté à tort : %s", q)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}
}

// lireScelle returns the plaintext of the encrypted file c (relative to
// dossier).
func lireScelle(cles *chiffrement.Trousseau, dossier, c string) ([]byte, error) {
	scelle, err := os.ReadFile(filepath.Join(dossier, filepath.FromSlash(c)))
	if err != nil {
		return nil, err
	}
	return cles.Ouvrir(scelle)
}
