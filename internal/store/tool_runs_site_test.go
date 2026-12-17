package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

// Migration 999_tool_runs_site: past runs take the box's site at lance_le
// (history), a run outside any history row takes the box's current site, a
// history row without a site leaves the run without one; the trigger fills
// site_id of the runs inserted afterwards, as the writer does (no site_id).
func TestToolRunsSiteMigrationAndTrigger(t *testing.T) {
	const migration = "999_tool_runs_site.sql"
	noms := storetest.Migrations(t)
	i := slices.Index(noms, migration)
	if i < 1 {
		t.Fatalf("%s not found", migration)
	}
	chemin := filepath.Join(t.TempDir(), "relais.db")
	storetest.Construire(t, chemin, noms[i-1])

	brute, err := sql.Open("sqlite3", "file:"+chemin+"?_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sites (id, nom, cree_le) VALUES (11, 'A', 0), (12, 'B', 0)`,
		// 1: A then B (moved at 1000); 2: gap in its history, now on B;
		// 3: no site; 4: A, B, A again (moved back); 5: A, moved to B while a run is going.
		`INSERT INTO boitiers (id, nom, site_id, cree_le) VALUES (1, 'b1', 12, 0), (2, 'b2', 12, 0), (3, 'b3', NULL, 0), (4, 'b4', 11, 0), (5, 'b5', 12, 0)`,
		`INSERT INTO boitier_sites (boitier_id, site_id, du, au) VALUES
			(1, 11, 100, 1000), (1, 12, 1000, NULL),
			(2, 11, 100, 500), (2, 12, 900, NULL),
			(3, NULL, 100, NULL),
			(4, 11, 100, 1000), (4, 12, 1000, 2000), (4, 11, 2000, NULL),
			(5, 11, 100, 1000), (5, 12, 1000, NULL)`,
	} {
		if _, err := brute.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	type run struct {
		id    string
		box   int
		lance int
		fini  any
		site  any // expected
	}
	runs := []run{
		{"r1a", 1, 500, 510, 11},   // before the move: A
		{"r1b", 1, 1000, 1010, 12}, // at the move instant: B (du <= lance_le < au)
		{"r2gap", 2, 700, 710, 12}, // in the gap: current site
		{"r3", 3, 300, 310, nil},   // box without a site
		{"r4a", 4, 500, 510, 11},
		{"r4b", 4, 1500, 1510, 12},
		{"r4c", 4, 2500, 2510, 11},
		{"r5run", 5, 900, nil, 11}, // still running at the migration
	}
	for _, r := range runs {
		if _, err := brute.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le, fini_le) VALUES (?, ?, 'scan', '{}', ?, ?)`,
			r.id, r.box, r.lance, r.fini); err != nil {
			t.Fatal(err)
		}
	}
	brute.Close()

	db, err := Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	verifier := func(id string, attendu any) {
		t.Helper()
		var s sql.NullInt64
		if err := db.QueryRow(`SELECT site_id FROM outils_executions WHERE id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		switch a := attendu.(type) {
		case nil:
			if s.Valid {
				t.Errorf("%s: site %d, none expected", id, s.Int64)
			}
		case int:
			if !s.Valid || s.Int64 != int64(a) {
				t.Errorf("%s: site %v, %d expected", id, s, a)
			}
		}
	}
	for _, r := range runs {
		verifier(r.id, r.site)
	}

	// Trigger: the writer's own statement (lancement.go), no site_id.
	for id, box := range map[string]int{"n1": 1, "n3": 3, "n4": 4} {
		if _, err := db.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_par, lance_le) VALUES (?, ?, 'scan', '{}', NULL, 3000)`, id, box); err != nil {
			t.Fatal(err)
		}
	}
	verifier("n1", 12)
	verifier("n3", nil)
	verifier("n4", 11)

	// A move afterwards does not touch the runs already recorded.
	if _, err := db.Exec(`UPDATE boitiers SET site_id = 11 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	verifier("n1", 12)
	verifier("r1a", 11)

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, migration).Scan(&n); err != nil || n != 1 {
		t.Errorf("migration recorded %d times, err %v", n, err)
	}
}
