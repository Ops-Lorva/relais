package apptest

import (
	"database/sql"
	"testing"
)

// SiteParDefaut creates the default site (migration 800) with identifier
// id, named nom, as the installation of a hub does.
func SiteParDefaut(t testing.TB, db *sql.DB, id int64, nom string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO sites (id, nom, cree_le, par_defaut) VALUES (?, ?, 0, 1)`, id, nom); err != nil {
		t.Fatal(err)
	}
}
