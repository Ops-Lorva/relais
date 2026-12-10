package apptest

import (
	"database/sql"
	"testing"
)

// AccorderGroupe creates a site group named nom with the given sites,
// grants it to account utilisateurID and returns the group's identifier.
// The sites and the account must exist.
func AccorderGroupe(t testing.TB, db *sql.DB, utilisateurID int64, nom string, sites ...int64) int64 {
	t.Helper()
	res, err := db.Exec(`INSERT INTO groupes_sites (nom, cree_le) VALUES (?, 1)`, nom)
	if err != nil {
		t.Fatal(err)
	}
	groupe, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sites {
		if _, err := db.Exec(`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (?, ?, 1)`, groupe, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (?, ?, 1)`, utilisateurID, groupe); err != nil {
		t.Fatal(err)
	}
	return groupe
}

// ArchiverGroupe archives the group (retire_le): its sites are no longer
// open to anyone.
func ArchiverGroupe(t testing.TB, db *sql.DB, groupe int64) {
	t.Helper()
	if _, err := db.Exec(`UPDATE groupes_sites SET retire_le = 2 WHERE id = ?`, groupe); err != nil {
		t.Fatal(err)
	}
}
