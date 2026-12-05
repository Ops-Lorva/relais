package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// instantane rend, par table, le contenu des colonnes données (toutes les
// lignes, dans l'ordre du rowid) ; tables et colonnes lues dans db.
func instantane(t *testing.T, db *sql.DB) (contenus map[string]string, colonnes map[string][]string) {
	t.Helper()
	contenus, colonnes = map[string]string{}, map[string][]string{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	for _, table := range tables {
		cols, err := db.Query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
		if err != nil {
			t.Fatal(err)
		}
		for cols.Next() {
			var c string
			if err := cols.Scan(&c); err != nil {
				t.Fatal(err)
			}
			colonnes[table] = append(colonnes[table], c)
		}
		cols.Close()
	}
	for _, table := range tables {
		contenus[table] = contenu(t, db, table, colonnes[table])
	}
	return contenus, colonnes
}

// contenu rend les colonnes cols de toutes les lignes de table, en texte.
func contenu(t *testing.T, db *sql.DB, table string, cols []string) string {
	t.Helper()
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = `quote("` + c + `")`
	}
	rows, err := db.Query(`SELECT ` + strings.Join(q, ` || '|' || `) + ` FROM "` + table + `" ORDER BY rowid`)
	if err != nil {
		t.Fatalf("%s : %v", table, err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(&b, l)
	}
	return b.String()
}

// TestMigration700SurBase061 : la migration 700 ajoute les noms lus et
// choisis aux consoles, les connexions déclarées et le marqueur sensible
// des dossiers, sans changer aucune ligne de la base 0.6.1.
func TestMigration700SurBase061(t *testing.T) {
	ctx := context.Background()
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avant, colonnes := instantane(t, brute)
	brute.Close()

	// Les migrations suivantes remplissent ces colonnes (710) : seule 700
	// est appliquée ici.
	db := ouvrirJusqua(t, chemin, "700_refonte.sql")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '700_refonte.sql'`); n != 1 {
		t.Fatalf("700 appliquée %d fois", n)
	}
	// Aucune ligne changée sur les colonnes de 0.6.1 (les tables renommées
	// par des migrations ultérieures sont vérifiées par leurs propres tests).
	apres, _ := instantane(t, db)
	for table, cols := range colonnes {
		if _, ok := apres[table]; !ok {
			continue
		}
		got := contenu(t, db, table, cols)
		if table == "schema_migrations" && strings.HasPrefix(got, avant[table]) {
			continue // suivi des migrations : lignes ajoutées seulement
		}
		if got != avant[table] {
			t.Errorf("table %s changée :\navant %s\naprès %s", table, avant[table], got)
		}
	}
	for q, n := range map[string]int{
		`SELECT COUNT(*) FROM ports_console WHERE nom_lu IS NULL AND nom_lu_le IS NULL AND nom_choisi IS NULL`: 5,
		`SELECT COUNT(*) FROM dossiers WHERE sensible = 0`:                                                     4,
		`SELECT COUNT(*) FROM connexions_declarees`:                                                            0,
	} {
		if got := compter(t, db, q); got != n {
			t.Errorf("%s : %d, attendu %d", q, got, n)
		}
	}

	for _, q := range []string{
		`UPDATE ports_console SET nom_lu = 'sw-nord-01', nom_lu_le = 1796000000 WHERE boitier_id = 1 AND port_id = 'console1'`,
		`UPDATE ports_console SET nom_choisi = 'Cœur de réseau' WHERE boitier_id = 1 AND port_id = 'console1'`,
		`INSERT INTO dossiers (parent_id, nom, site_id, sensible, cree_le) VALUES (3, 'Configurations', 1, 1, 1796000000)`,
		`INSERT INTO connexions_declarees (id, boitier_id, type, adresse, ajoutee_par, ajoutee_le) VALUES (1, 1, 'ssh', '192.0.2.11', 1, 1796000000)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, nom_lu, nom_lu_le, nom_choisi, cle_hote, ajoutee_le)
			VALUES (1, 'telnet', '192.0.2.11', 23, 'sw-nord-01', 1796000000, 'Accès telnet', NULL, 1796000000)`,
		// Même adresse, autre port, autre boîtier : distinctes.
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (1, 'ssh', '192.0.2.11', 2222, 1796000000)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (2, 'ssh', '192.0.2.11', 1796000000)`,
		// Retirée : la ligne reste, l'adresse peut être redéclarée.
		`UPDATE connexions_declarees SET retiree_le = 1796000100 WHERE id = 1`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (1, 'ssh', '192.0.2.11', 1796000200)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	var port int
	if err := db.QueryRow(`SELECT port FROM connexions_declarees WHERE id = 1`).Scan(&port); err != nil || port != 22 {
		t.Fatalf("port par défaut %d %v", port, err)
	}
	for _, q := range []string{
		// Une adresse active par (boîtier, type, adresse, port).
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (1, 'ssh', '192.0.2.11', 1)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (1, 'console', '192.0.2.12', 1)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (1, 'http', '192.0.2.12', 1)`,
		`INSERT INTO connexions_declarees (boitier_id, type, ajoutee_le) VALUES (1, 'ssh', 1)`,
		`INSERT INTO connexions_declarees (type, adresse, ajoutee_le) VALUES ('ssh', '192.0.2.12', 1)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (99, 'ssh', '192.0.2.12', 1)`,
		`INSERT INTO dossiers (parent_id, nom, site_id, sensible, cree_le) VALUES (NULL, 'Sans marqueur', NULL, NULL, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("accepté à tort : %s", q)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}
}
