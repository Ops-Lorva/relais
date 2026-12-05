package apptest

import (
	"database/sql"
	"testing"
)

// SiteParDefaut crée le site par défaut (migration 800) d'identifiant id,
// nommé nom, comme le fait l'installation d'un hub.
func SiteParDefaut(t testing.TB, db *sql.DB, id int64, nom string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO sites (id, nom, cree_le, par_defaut) VALUES (?, ?, 0, 1)`, id, nom); err != nil {
		t.Fatal(err)
	}
}
