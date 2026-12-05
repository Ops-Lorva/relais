package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// droits rend « utilisateur:site » pour chaque ligne de la requête q,
// triées, séparées par des espaces.
func droits(t *testing.T, db *sql.DB, q string) string {
	t.Helper()
	rows, err := db.Query(q)
	if err != nil {
		t.Fatalf("%s : %v", q, err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var u, s int64
		if err := rows.Scan(&u, &s); err != nil {
			t.Fatal(err)
		}
		l = append(l, fmt.Sprintf("%d:%d", u, s))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(l, " ")
}

const (
	droitsDirects = `SELECT utilisateur_id, site_id FROM utilisateur_sites ORDER BY 1, 2`
	droitsOuverts = `SELECT DISTINCT utilisateur_id, site_id FROM sites_ouverts ORDER BY 1, 2`
)

// TestMigration740SurBase061 : la migration 740 ajoute les groupes de
// sites et la vue sites_ouverts sans changer aucune ligne ; sans groupe,
// les sites ouverts à chaque compte sont exactement ses droits directs.
func TestMigration740SurBase061(t *testing.T) {
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avant, colonnes := instantane(t, brute)
	directs := droits(t, brute, droitsDirects)
	brute.Close()
	if directs == "" {
		t.Fatal("base témoin sans droit direct")
	}

	db := ouvrirJusqua(t, chemin, "740_groupes.sql")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '740_groupes.sql'`); n != 1 {
		t.Fatalf("740 appliquée %d fois", n)
	}
	apres, _ := instantane(t, db)
	for table, cols := range colonnes {
		if _, ok := apres[table]; !ok {
			continue // renommée par une migration antérieure, vérifiée par son test
		}
		if table == "identifiants" || table == "operations" {
			continue // copies des globaux (730), vérifiées par son test
		}
		got := contenu(t, db, table, cols)
		if table == "schema_migrations" && strings.HasPrefix(got, avant[table]) {
			continue
		}
		if got != avant[table] {
			t.Errorf("table %s changée :\navant %s\naprès %s", table, avant[table], got)
		}
	}
	if got := droits(t, db, droitsOuverts); got != directs {
		t.Errorf("sites ouverts %q, droits directs 0.6.1 %q", got, directs)
	}
	for _, table := range []string{"groupes_sites", "groupe_sites", "utilisateur_groupes"} {
		if n := compter(t, db, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("%s : %d lignes", table, n)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'groupe_sites' AND sql LIKE '%(site_id)%'`); n != 1 {
		t.Errorf("index groupe_sites(site_id) : %d", n)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}
}

// ouvrirGroupes ouvre une base neuve avec trois sites et trois comptes :
// 1 admin, 2 technicienne du site 1, 3 technicien sans site.
func ouvrirGroupes(t *testing.T) *sql.DB {
	t.Helper()
	db, err := Ouvrir(context.Background(), t.TempDir()+"/relais.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Nord', 0), (2, 'Est', 0), (3, 'Sud', 0)`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES
			(1, 'a@example.test', 'A', 'admin', 'x', 0), (2, 'b@example.test', 'B', 'technicien', 'x', 0), (3, 'c@example.test', 'C', 'technicien', 'x', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	return db
}

func executer(t *testing.T, db *sql.DB, qs ...string) {
	t.Helper()
	for _, q := range qs {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
}

// TestSitesParGroupe : un compte voit les sites d'un groupe qui lui est
// accordé, et plus après le retrait du site, du groupe ou de l'accord ;
// aucune ligne n'est supprimée.
func TestSitesParGroupe(t *testing.T) {
	db := ouvrirGroupes(t)
	executer(t, db,
		`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (1, 'Région Est', 10)`,
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 2, 10), (1, 3, 10)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (3, 1, 10)`,
	)
	if got := droits(t, db, droitsOuverts); got != "2:1 3:2 3:3" {
		t.Fatalf("groupe accordé : %q", got)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM sites_ouverts WHERE utilisateur_id = 3 AND groupe_id = 1`); n != 2 {
		t.Errorf("groupe d'origine : %d lignes", n)
	}
	// Site retiré du groupe.
	executer(t, db, `UPDATE groupe_sites SET retire_le = 20 WHERE groupe_id = 1 AND site_id = 3`)
	if got := droits(t, db, droitsOuverts); got != "2:1 3:2" {
		t.Errorf("site retiré : %q", got)
	}
	// Le site revient : nouvelle ligne, l'ancienne reste.
	executer(t, db, `INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 3, 30)`)
	if got := droits(t, db, droitsOuverts); got != "2:1 3:2 3:3" {
		t.Errorf("site rendu : %q", got)
	}
	// Accord retiré.
	executer(t, db, `UPDATE utilisateur_groupes SET retire_le = 40 WHERE utilisateur_id = 3 AND groupe_id = 1`)
	if got := droits(t, db, droitsOuverts); got != "2:1" {
		t.Errorf("accord retiré : %q", got)
	}
	// Groupe archivé : l'accord en cours ne compte plus.
	executer(t, db, `INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (3, 1, 50)`)
	if got := droits(t, db, droitsOuverts); got != "2:1 3:2 3:3" {
		t.Errorf("accord rendu : %q", got)
	}
	executer(t, db, `UPDATE groupes_sites SET retire_le = 60 WHERE id = 1`)
	if got := droits(t, db, droitsOuverts); got != "2:1" {
		t.Errorf("groupe archivé : %q", got)
	}
	for q, n := range map[string]int{
		`SELECT COUNT(*) FROM groupes_sites`:       1,
		`SELECT COUNT(*) FROM groupe_sites`:        3,
		`SELECT COUNT(*) FROM utilisateur_groupes`: 2,
		`SELECT COUNT(*) FROM groupes_en_cours`:    0,
	} {
		if got := compter(t, db, q); got != n {
			t.Errorf("%s : %d, attendu %d", q, got, n)
		}
	}
	// Un site ou un accord actif en double est refusé ; un groupe ou un
	// site inconnu aussi.
	executer(t, db, `UPDATE groupes_sites SET retire_le = NULL WHERE id = 1`)
	for _, q := range []string{
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 2, 70)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (3, 1, 70)`,
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (9, 2, 70)`,
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 9, 70)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (9, 1, 70)`,
		`INSERT INTO groupes_sites (nom, cree_le) VALUES (NULL, 70)`,
	} {
		if _, err := db.Exec(q); err == nil {
			t.Errorf("accepté à tort : %s", q)
		}
	}
}

// TestSansDoublon : un site ouvert par droit direct et par deux groupes
// garde une ligne par origine ; la lecture DISTINCT le rend une fois.
func TestSansDoublon(t *testing.T) {
	db := ouvrirGroupes(t)
	executer(t, db,
		`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (1, 'G1', 10), (2, 'G2', 10)`,
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 1, 10), (2, 1, 10), (2, 2, 10)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (2, 1, 10), (2, 2, 10)`,
	)
	if n := compter(t, db, `SELECT COUNT(*) FROM sites_ouverts WHERE utilisateur_id = 2 AND site_id = 1`); n != 3 {
		t.Errorf("origines du site 1 : %d", n)
	}
	if got := droits(t, db, droitsOuverts); got != "2:1 2:2" {
		t.Errorf("sites ouverts : %q", got)
	}
}
