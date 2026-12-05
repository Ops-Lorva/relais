package apptest

import (
	"database/sql"
	"testing"
)

// AccorderGroupe crée un groupe de sites nommé nom avec les sites donnés,
// l'accorde au compte utilisateurID et rend l'identifiant du groupe. Les
// sites et le compte doivent exister.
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

// ArchiverGroupe archive le groupe (retire_le) : ses sites ne sont plus
// ouverts à personne.
func ArchiverGroupe(t testing.TB, db *sql.DB, groupe int64) {
	t.Helper()
	if _, err := db.Exec(`UPDATE groupes_sites SET retire_le = 2 WHERE id = ?`, groupe); err != nil {
		t.Fatal(err)
	}
}
