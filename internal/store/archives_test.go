package store

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
)

// tablesInventaire : tables de l'inventaire de la 0.6, renommées
// archive_<nom> par la migration 790.
var tablesInventaire = []string{"equipements", "equipement_connexions", "candidats", "equipement_interfaces", "equipement_vlans",
	"equipement_voisins", "stockages", "equipement_fichiers", "equipement_executions"}

// TestMigration790SurBase061 : la migration 790 renomme chaque table
// d'inventaire en archive_<nom> sans perdre une ligne ni une colonne ;
// les clés étrangères qui les visaient (operations, archive_configs, et
// les tables archivées entre elles) suivent le renommage ;
// PRAGMA foreign_key_check reste vide ; aucune autre table ne change.
func TestMigration790SurBase061(t *testing.T) {
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avant, colonnes := instantane(t, brute)
	brute.Close()

	// Une autre copie, arrêtée juste avant 790 : ce qui change ensuite
	// vient de 790.
	copie, _ := chargerBase061(t)
	avant790 := ouvrirJusqua(t, copie, "780")
	intermediaire, colsIntermediaires := instantane(t, avant790)
	// archive_le et modifie_le des copies d'identifiants : heure de 730,
	// propre à chaque copie de la base.
	colsIdentifiants := slices.DeleteFunc(slices.Clone(colsIntermediaires["identifiants"]),
		func(c string) bool { return c == "archive_le" || c == "modifie_le" })
	identifiantsIntermediaires := contenu(t, avant790, "identifiants", colsIdentifiants)
	avant790.Close()

	db := ouvrirJusqua(t, chemin, "799")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '790_archives.sql'`); n != 1 {
		t.Fatalf("790 appliquée %d fois", n)
	}
	for _, table := range tablesInventaire {
		if n := compter(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = '`+table+`'`); n != 0 {
			t.Errorf("la table %s existe encore", table)
		}
		if got := contenu(t, db, "archive_"+table, colonnes[table]); got != avant[table] {
			t.Errorf("archive_%s :\navant %s\naprès %s", table, avant[table], got)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM archive_equipements`); n == 0 {
		t.Fatal("base témoin sans équipement : le test ne prouve rien")
	}
	// Les autres tables sont celles d'avant 790, à l'identique.
	apres, _ := instantane(t, db)
	for table, cols := range colsIntermediaires {
		if strings.HasPrefix(table, "archive_") && apres[table] == "" {
			continue
		}
		if _, inventaire := apres[table]; !inventaire {
			continue
		}
		if table == "schema_migrations" {
			continue // notée appliquée d'avance par Limiter dans la copie
		}
		if table == "identifiants" {
			// archive_le et modifie_le des copies : heure de 730, posée
			// à l'ouverture de chaque copie.
			if got := contenu(t, db, table, colsIdentifiants); got != identifiantsIntermediaires {
				t.Errorf("table identifiants changée par 790 :\navant %s\naprès %s", identifiantsIntermediaires, got)
			}
			continue
		}
		if got := contenu(t, db, table, cols); got != intermediaire[table] {
			t.Errorf("table %s changée par 790 :\navant %s\naprès %s", table, intermediaire[table], got)
		}
	}
	// Clés étrangères renommées avec la table visée.
	for _, c := range []struct{ table, cible string }{
		{"operations", "archive_equipements"},
		{"archive_configs", "archive_equipements"},
		{"archive_equipement_connexions", "archive_equipements"},
		{"archive_stockages", "archive_equipements"},
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list(?) WHERE "table" = ?`, c.table, c.cible).Scan(&n); err != nil || n == 0 {
			t.Errorf("%s ne vise pas %s (%d, %v)", c.table, c.cible, n, err)
		}
	}
	for _, table := range []string{"operations", "archive_configs"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list(?) WHERE "table" IN ('equipements', 'candidats', 'stockages')`, table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s vise encore une table renommée (%d, %v)", table, n, err)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}
	var integrite string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrite); err != nil || integrite != "ok" {
		t.Errorf("integrity_check : %q %v", integrite, err)
	}
	// Une opération 0.6.1 garde son equipement_id, valide.
	if n := compter(t, db, `SELECT COUNT(*) FROM operations o JOIN archive_equipements e ON e.id = o.equipement_id`); n != 2 {
		t.Errorf("%d opérations reliées à leur équipement archivé, 2 attendues", n)
	}
	// Rouverte : 790 n'est pas rejouée, rien ne bouge.
	db.Close()
	db = ouvrirJusqua(t, chemin, "799")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '790_archives.sql'`); n != 1 {
		t.Fatalf("790 appliquée %d fois après réouverture", n)
	}
	if got := contenu(t, db, "archive_equipements", colonnes["equipements"]); got != avant["equipements"] {
		t.Error("archive_equipements changée par la réouverture")
	}
}
