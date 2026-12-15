package store

import (
	"path/filepath"
	"strconv"
	"testing"
)

// TestMigrationDroitsFonctionTwice: a 1.36.1 database (the repository's
// migrations up to 999_web_sessions_activity), the owner's cases, the
// migration run twice: no active duplicate, no row deleted, nothing
// retired.
func TestMigrationDroitsFonctionTwice(t *testing.T) {
	db := ouvrirJusqua(t, filepath.Join(t.TempDir(), "relais.db"), "999_web_sessions_activity.sql")
	for _, q := range []string{
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (3, 'web libre seul', 0), (4, 'ssh libre seul', 0), (5, 'les deux', 0),
			(6, 'base retiree', 0), (7, 'libre retire', 0), (8, 'inconnu', 0)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le, retire_le) VALUES
			(3, 'web.libre', 1, NULL),
			(4, 'ssh.libre', 1, NULL),
			(5, 'web.libre', 1, NULL), (5, 'web.ouvrir', 1, NULL), (5, 'ssh.libre', 1, NULL), (5, 'ssh.declare', 1, NULL),
			(6, 'web.libre', 1, NULL), (6, 'web.ouvrir', 1, 5), (6, 'ssh.libre', 1, NULL), (6, 'ssh.declare', 1, 5),
			(7, 'web.libre', 1, 5), (7, 'ssh.libre', 1, 5),
			(8, 'zz.inconnu', 1, NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	nb := func(q string) int { return compter(t, db, q) }
	avant := nb(`SELECT COUNT(*) FROM groupe_droits`)
	avantAdmin := nb(`SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 1`)
	sqlMigration, err := migrations.ReadFile("migrations/" + migrationDroitsFonction)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := db.Exec(string(sqlMigration)); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	actif := func(g int, d string) int {
		return nb(`SELECT COUNT(*) FROM groupe_droits WHERE retire_le IS NULL AND groupe_id = ` + strconv.Itoa(g) + ` AND droit = '` + d + `'`)
	}
	// The retired right alone: receives its function's right, once.
	for g, d := range map[int]string{3: "web.ouvrir", 4: "ssh.declare"} {
		if n := actif(g, d); n != 1 {
			t.Errorf("group %d %s: %d active rows", g, d, n)
		}
	}
	// The function's right retired, the old one active: the function's
	// right is active again (a new row), the retired row stays.
	for _, d := range []string{"web.ouvrir", "ssh.declare"} {
		if n := actif(6, d); n != 1 {
			t.Errorf("group 6 %s: %d active", d, n)
		}
		if n := nb(`SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 6 AND droit = '` + d + `' AND retire_le = 5`); n != 1 {
			t.Errorf("group 6 %s: retired row gone (%d)", d, n)
		}
	}
	// The old right retired: nothing.
	if n := nb(`SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 7 AND retire_le IS NULL`); n != 0 {
		t.Errorf("group 7: %d active", n)
	}
	// Both, unknown, Administrator: unchanged.
	if n := nb(`SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 5`); n != 4 {
		t.Errorf("group 5: %d rows", n)
	}
	if n := nb(`SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 8`); n != 1 {
		t.Errorf("group 8: %d rows", n)
	}
	if n := nb(`SELECT COUNT(*) FROM groupe_droits WHERE groupe_id = 1`); n != avantAdmin {
		t.Errorf("Administrator: %d rows, %d before", n, avantAdmin)
	}
	// +1 (g3) +1 (g4) +2 (g6) = 4 new rows, none deleted.
	if apres := nb(`SELECT COUNT(*) FROM groupe_droits`); apres != avant+4 {
		t.Errorf("%d rows, want %d", apres, avant+4)
	}
	if n := nb(`SELECT COUNT(*) FROM (SELECT groupe_id, droit FROM groupe_droits WHERE retire_le IS NULL GROUP BY 1, 2 HAVING COUNT(*) > 1)`); n != 0 {
		t.Errorf("%d active duplicates", n)
	}
}
