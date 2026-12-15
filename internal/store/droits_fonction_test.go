package store

import (
	"path/filepath"
	"testing"
)

// migrationDroitsFonction: web.libre and ssh.libre leave the catalog.
const migrationDroitsFonction = "999_web_ssh_rights_merged.sql"

// TestDroitsFonction: a group that had web.libre or ssh.libre without the
// right of its function receives it, nobody loses an access; a group that
// already had it, or whose old right was removed, is left as is; no row is
// deleted, the old codes stay.
func TestDroitsFonction(t *testing.T) {
	db := ouvrirJusqua(t, filepath.Join(t.TempDir(), "relais.db"), "999_web_sessions_activity.sql")
	for _, q := range []string{
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (3, 'Libres', 0), (4, 'Les deux', 0), (5, 'Retiré', 0)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le, retire_le) VALUES
			(3, 'web.libre', 1, NULL), (3, 'ssh.libre', 1, NULL),
			(4, 'web.libre', 1, NULL), (4, 'web.ouvrir', 1, NULL), (4, 'ssh.libre', 1, NULL), (4, 'ssh.declare', 1, NULL),
			(5, 'web.libre', 1, 2), (5, 'ssh.libre', 1, 2)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var avant int
	if err := db.QueryRow(`SELECT COUNT(*) FROM groupe_droits`).Scan(&avant); err != nil {
		t.Fatal(err)
	}
	sqlMigration, err := migrations.ReadFile("migrations/" + migrationDroitsFonction)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(sqlMigration)); err != nil {
		t.Fatal(err)
	}
	actifs := func(groupe int) map[string]int {
		t.Helper()
		lignes, err := db.Query(`SELECT droit, COUNT(*) FROM groupe_droits WHERE groupe_id = ? AND retire_le IS NULL GROUP BY droit`, groupe)
		if err != nil {
			t.Fatal(err)
		}
		defer lignes.Close()
		m := map[string]int{}
		for lignes.Next() {
			var d string
			var n int
			lignes.Scan(&d, &n)
			m[d] = n
		}
		return m
	}
	if g := actifs(3); g["web.ouvrir"] != 1 || g["ssh.declare"] != 1 || g["web.libre"] != 1 || g["ssh.libre"] != 1 {
		t.Errorf("groupe 3 : %v", g)
	}
	if g := actifs(4); len(g) != 4 || g["web.ouvrir"] != 1 || g["ssh.declare"] != 1 {
		t.Errorf("groupe 4 : %v", g)
	}
	if g := actifs(5); len(g) != 0 {
		t.Errorf("groupe 5 : %v", g)
	}
	var apres int
	if err := db.QueryRow(`SELECT COUNT(*) FROM groupe_droits`).Scan(&apres); err != nil {
		t.Fatal(err)
	}
	if apres != avant+2 {
		t.Errorf("%d lignes, attendu %d", apres, avant+2)
	}
}
