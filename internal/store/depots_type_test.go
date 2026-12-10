package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestDepotsType (red team J6): depots.type only accepts running,
// startup, autre or NULL; the backfill of earlier drops gives them the
// type of the configuration they created, or of the box's configuration
// with the same content; the others stay without a type.
func TestDepotsType(t *testing.T) {
	// configs is renamed by 720: the database stops before.
	db := ouvrirJusqua(t, filepath.Join(t.TempDir(), "relais.db"), "635_depots_type.sql")
	for _, q := range []string{
		`INSERT INTO boitiers(id, nom) VALUES (4, 'Relais-04'), (5, 'Relais-05')`,
		`INSERT INTO configs(boitier_id, type, nom, chemin, sha256, execution_id, origine, recue_le) VALUES
			(4, 'running', 'running.txt', 'c/1', 'aaa', 'h-0000000000000001', 'script', 1),
			(4, 'startup', 'startup.txt', 'c/2', 'bbb', 'h-0000000000000001', 'script', 1)`,
		`INSERT INTO depots(id, execution_id, boitier_id, nom, sha256) VALUES
			(1, 'h-0000000000000001', 4, 'running.txt', 'aaa'),
			(2, 'h-0000000000000002', 4, 'copie.txt', 'bbb'),
			(3, 'h-0000000000000002', 4, 'rapport.md', 'ccc'),
			(4, 'h-0000000000000003', 5, 'autre-boitier.txt', 'aaa')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	brut, err := migrations.ReadFile("migrations/635_depots_type.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, reprise, _ := strings.Cut(string(brut), "'autre'));") // after the ALTER TABLE
	if _, err := db.Exec(reprise); err != nil {
		t.Fatal(err)
	}
	for id, attendu := range map[int]string{1: "running", 2: "startup", 3: "", 4: ""} {
		var typ string
		if err := db.QueryRow(`SELECT IFNULL(type, '') FROM depots WHERE id = ?`, id).Scan(&typ); err != nil || typ != attendu {
			t.Errorf("dépôt %d : %q %v, %q attendu", id, typ, err, attendu)
		}
	}
	if _, err := db.Exec(`UPDATE depots SET type = 'brouillon' WHERE id = 3`); err == nil {
		t.Error("type hors liste accepté")
	}
}
