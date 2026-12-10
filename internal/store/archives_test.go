package store

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
)

// tablesInventaire: the 0.6 inventory tables, renamed archive_<name> by
// migration 790.
var tablesInventaire = []string{"equipements", "equipement_connexions", "candidats", "equipement_interfaces", "equipement_vlans",
	"equipement_voisins", "stockages", "equipement_fichiers", "equipement_executions"}

// TestMigration790SurBase061: migration 790 renames each inventory table
// to archive_<name> without losing a row or a column; the foreign keys
// that targeted them (operations, archive_configs, and the archived
// tables among themselves) follow the renaming; PRAGMA foreign_key_check
// stays empty; no other table changes.
func TestMigration790SurBase061(t *testing.T) {
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avant, colonnes := instantane(t, brute)
	brute.Close()

	// Another copy, stopped just before 790: what changes afterwards comes
	// from 790.
	copie, _ := chargerBase061(t)
	avant790 := ouvrirJusqua(t, copie, "780")
	intermediaire, colsIntermediaires := instantane(t, avant790)
	// archive_le and modifie_le of the credential copies: time of 730,
	// specific to each copy of the database.
	colsIdentifiants := slices.DeleteFunc(slices.Clone(colsIntermediaires["identifiants"]),
		func(c string) bool { return c == "archive_le" || c == "modifie_le" })
	identifiantsIntermediaires := contenu(t, avant790, "identifiants", colsIdentifiants)
	avant790.Close()

	db := ouvrirJusqua(t, chemin, "799")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '790_archives.sql'`); n != 1 {
		t.Fatalf("790 appliquée %d fois", n)
	}
	for _, table := range tablesInventaire {
		if n := compter(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = '`+table+`'`); n != 0 {
			t.Errorf("la table %s existe encore", table)
		}
		if got := contenu(t, db, "archive_"+table, colonnes[table]); got != avant[table] {
			t.Errorf("archive_%s :\navant %s\naprès %s", table, avant[table], got)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM archive_equipements`); n == 0 {
		t.Fatal("base témoin sans équipement : le test ne prouve rien")
	}
	// The other tables are those from before 790, identical.
	apres, _ := instantane(t, db)
	for table, cols := range colsIntermediaires {
		if strings.HasPrefix(table, "archive_") && apres[table] == "" {
			continue
		}
		if _, inventaire := apres[table]; !inventaire {
			continue
		}
		if table == "schema_migrations" {
			continue // recorded as already applied by Limiter in the copy
		}
		if table == "identifiants" {
			// archive_le and modifie_le of the copies: time of 730, set when each
			// copy is opened.
			if got := contenu(t, db, table, colsIdentifiants); got != identifiantsIntermediaires {
				t.Errorf("table identifiants changée par 790 :\navant %s\naprès %s", identifiantsIntermediaires, got)
			}
			continue
		}
		if got := contenu(t, db, table, cols); got != intermediaire[table] {
			t.Errorf("table %s changée par 790 :\navant %s\naprès %s", table, intermediaire[table], got)
		}
	}
	// Foreign keys renamed along with the targeted table.
	for _, c := range []struct{ table, cible string }{
		{"operations", "archive_equipements"},
		{"archive_configs", "archive_equipements"},
		{"archive_equipement_connexions", "archive_equipements"},
		{"archive_stockages", "archive_equipements"},
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list(?) WHERE "table" = ?`, c.table, c.cible).Scan(&n); err != nil || n == 0 {
			t.Errorf("%s ne vise pas %s (%d, %v)", c.table, c.cible, n, err)
		}
	}
	for _, table := range []string{"operations", "archive_configs"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list(?) WHERE "table" IN ('equipements', 'candidats', 'stockages')`, table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s vise encore une table renommée (%d, %v)", table, n, err)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}
	var integrite string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrite); err != nil || integrite != "ok" {
		t.Errorf("integrity_check : %q %v", integrite, err)
	}
	// A 0.6.1 operation keeps its equipement_id, valid.
	if n := compter(t, db, `SELECT COUNT(*) FROM operations o JOIN archive_equipements e ON e.id = o.equipement_id`); n != 2 {
		t.Errorf("%d opérations reliées à leur équipement archivé, 2 attendues", n)
	}
	// Reopened: 790 is not replayed, nothing moves.
	db.Close()
	db = ouvrirJusqua(t, chemin, "799")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '790_archives.sql'`); n != 1 {
		t.Fatalf("790 appliquée %d fois après réouverture", n)
	}
	if got := contenu(t, db, "archive_equipements", colonnes["equipements"]); got != avant["equipements"] {
		t.Error("archive_equipements changée par la réouverture")
	}
}
