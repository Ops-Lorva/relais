package store

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// identifiantsCopies returns "copie_de:site:nom" for each copy of a
// global, sorted.
func identifiantsCopies(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`SELECT copie_de, site_id, nom, portee FROM identifiants WHERE copie_de IS NOT NULL ORDER BY copie_de, site_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var de, site int64
		var nom, portee string
		if err := rows.Scan(&de, &site, &nom, &portee); err != nil {
			t.Fatal(err)
		}
		l = append(l, fmt.Sprintf("%d:%d:%s:%s", de, site, nom, portee))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(l, " ")
}

// TestMigration730CopieParUsage: on the reference database, the global
// "Accès commun" (1), used by executions of sites Nord (1) and Sud (2) and
// by a pending operation at site Sud, is copied once into each of those
// sites, sealed values identical and unsealable; the global never used
// (2) is copied nowhere; the two originals are archived, no row is
// deleted, no other changes.
func TestMigration730CopieParUsage(t *testing.T) {
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avantIdentifiants := compter(t, brute, `SELECT COUNT(*) FROM identifiants`)
	brute.Close()

	db := ouvrirJusqua(t, chemin, "730_identifiants_sites.sql")
	if got := identifiantsCopies(t, db); got != "1:1:Accès commun:site 1:2:Accès commun:site" {
		t.Fatalf("copies : %q", got)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM identifiants`); n != avantIdentifiants+2 {
		t.Errorf("identifiants : %d, %d attendus", n, avantIdentifiants+2)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM identifiants WHERE portee = 'global' AND archive_le IS NOT NULL`); n != 2 {
		t.Errorf("globaux archivés : %d", n)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM identifiants WHERE portee != 'global' AND archive_le IS NOT NULL`); n != 0 {
		t.Errorf("non globaux archivés : %d", n)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM identifiants WHERE copie_de = 2`); n != 0 {
		t.Errorf("global jamais employé copié : %d", n)
	}
	// Values copied as is, unsealable with the hub's key.
	cles := cleBase061(t)
	rows, err := db.Query(`SELECT c.utilisateur, c.mdp, c.enable, g.utilisateur, g.mdp, g.enable
		FROM identifiants c JOIN identifiants g ON g.id = c.copie_de`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
		v := make([][]byte, 6)
		if err := rows.Scan(&v[0], &v[1], &v[2], &v[3], &v[4], &v[5]); err != nil {
			t.Fatal(err)
		}
		for k := range 3 {
			if string(v[k]) != string(v[k+3]) {
				t.Errorf("colonne %d recopiée différemment", k)
			}
			clair, err := cles.Ouvrir(v[k])
			if err != nil {
				t.Fatalf("colonne %d illisible : %v", k, err)
			}
			if k == 1 && string(clair) != "MotDePasse-Global-1" {
				t.Errorf("mot de passe descellé : %q", clair)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d copies lues", n)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}

	// Nothing else changes: database stopped at 720 versus database at 730.
	// The existing credential rows stay first, the copies follow; only
	// identifiant_id of the pending operations changes.
	chemin720, _ := chargerBase061(t)
	db720 := ouvrirJusqua(t, chemin720, "720_configs_fichiers.sql")
	avant, colonnes := instantane(t, db720)
	for table, cols := range colonnes {
		switch table {
		case "schema_migrations":
			// recorded as already applied by Limiter, in another order
		case "identifiants":
			if got := contenu(t, db, table, cols); !strings.HasPrefix(got, avant[table]) {
				t.Errorf("table %s changée :\navant %s\naprès %s", table, avant[table], got)
			}
		case "operations":
			var sans []string
			for _, c := range cols {
				if c != "identifiant_id" {
					sans = append(sans, c)
				}
			}
			if a, b := contenu(t, db720, table, sans), contenu(t, db, table, sans); a != b {
				t.Errorf("opérations changées :\navant %s\naprès %s", a, b)
			}
		default:
			if got := contenu(t, db, table, cols); got != avant[table] {
				t.Errorf("table %s changée :\navant %s\naprès %s", table, avant[table], got)
			}
		}
	}
}

// TestOperationEnAttenteRepointee: the pending operation (1, site Sud)
// that targeted the global points to its copy at site Sud; the finished
// operation (2) and the past executions keep their credential.
func TestOperationEnAttenteRepointee(t *testing.T) {
	chemin, _ := chargerBase061(t)
	db := ouvrirJusqua(t, chemin, "730_identifiants_sites.sql")
	var id, site int64
	var portee string
	if err := db.QueryRow(`SELECT i.id, i.site_id, i.portee FROM operations o JOIN identifiants i ON i.id = o.identifiant_id WHERE o.id = 1`).Scan(&id, &site, &portee); err != nil {
		t.Fatal(err)
	}
	if portee != "site" || site != 2 {
		t.Errorf("opération en attente : identifiant %d (%s, site %d)", id, portee, site)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM operations WHERE id = 2 AND identifiant_id = 3`); n != 1 {
		t.Error("opération terminée repointée")
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM executions WHERE identifiant_id = 1`); n != 3 {
		t.Errorf("exécutions passées : %d visent encore le global", n)
	}
}
