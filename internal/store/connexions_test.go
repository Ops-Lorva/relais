package store

import (
	"context"
	"database/sql"
	"net/netip"
	"slices"
	"sort"
	"testing"
)

// declarees061 rend, pour le boîtier b, les connexions qu'un hub 0.6.1
// tenait pour déclarées (executions.declarees au tag hub-0.6.1, même
// requête) : « type:adresse », triées.
func declarees061(t *testing.T, db *sql.DB, b int64, site sql.NullInt64) []string {
	t.Helper()
	var siteID any
	if site.Valid {
		siteID = site.Int64
	}
	rows, err := db.Query(`SELECT c.type, c.adresse FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
		WHERE c.declaree = 1 AND e.candidat = 0 AND c.type IN ('ssh', 'telnet') AND c.adresse IS NOT NULL
			AND (c.boitier_id = ? OR e.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))
		UNION ALL SELECT t.type, c.adresse FROM candidats c, (SELECT 'ssh' AS type UNION ALL SELECT 'telnet') t
		WHERE c.source = 'manuel' AND c.retire_le IS NULL AND (c.boitier_id = ? OR (c.site_id IS NOT NULL AND c.site_id = ?))`,
		b, b, siteID, b, siteID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	return lignesDeclarees(t, rows)
}

// lignesDeclarees lit des lignes (type, adresse) en « type:adresse »
// distinctes, triées.
func lignesDeclarees(t *testing.T, rows *sql.Rows) []string {
	t.Helper()
	var l []string
	for rows.Next() {
		var typ, adresse string
		if err := rows.Scan(&typ, &adresse); err != nil {
			t.Fatal(err)
		}
		a, err := netip.ParseAddr(adresse)
		if err != nil {
			t.Fatalf("adresse %q : %v", adresse, err)
		}
		if v := typ + ":" + a.String(); !slices.Contains(l, v) {
			l = append(l, v)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(l)
	return l
}

// TestMigration710SurBase061 : toute adresse déclarée en 0.6.1 l'est
// encore, boîtier par boîtier, dans connexions_declarees (déclaration au
// site recopiée sur chaque boîtier non révoqué du site) ; le nom de
// l'équipement devient le nom lu, celui d'un candidat ajouté à la main le
// nom choisi ; la console reliée à un équipement prend son nom lu. Aucune
// ligne source changée ; rejouée, la migration n'ajoute rien.
func TestMigration710SurBase061(t *testing.T) {
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avant, colonnes := instantane(t, brute)
	brute.Close()
	db := ouvrirJusqua(t, chemin, "710_connexions.sql")
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '710_connexions.sql'`); n != 1 {
		t.Fatalf("710 appliquée %d fois", n)
	}

	attendues := map[int64][]string{
		1: {"ssh:192.0.2.11", "ssh:192.0.2.12", "ssh:192.0.2.50", "telnet:192.0.2.50"},
		2: {"ssh:198.51.100.21", "ssh:198.51.100.50", "telnet:198.51.100.50"},
		3: {"ssh:203.0.113.31"},
		4: nil,
	}
	rows, err := db.Query(`SELECT id, site_id FROM boitiers ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	type boitier struct {
		id   int64
		site sql.NullInt64
	}
	var boitiers []boitier
	for rows.Next() {
		var b boitier
		if err := rows.Scan(&b.id, &b.site); err != nil {
			t.Fatal(err)
		}
		boitiers = append(boitiers, b)
	}
	rows.Close()
	if len(boitiers) != 4 {
		t.Fatalf("%d boîtiers", len(boitiers))
	}
	for _, b := range boitiers {
		r, err := db.Query(`SELECT type, adresse FROM connexions_declarees WHERE boitier_id = ? AND retiree_le IS NULL`, b.id)
		if err != nil {
			t.Fatal(err)
		}
		got := lignesDeclarees(t, r)
		r.Close()
		if !slices.Equal(got, attendues[b.id]) {
			t.Errorf("boîtier %d : %v, attendu %v", b.id, got, attendues[b.id])
		}
		// Rien de perdu par rapport à la règle de 0.6.1 (le boîtier révoqué
		// n'avait rien à son site).
		for _, v := range declarees061(t, db, b.id, b.site) {
			if !slices.Contains(got, v) {
				t.Errorf("boîtier %d : %s déclarée en 0.6.1, perdue", b.id, v)
			}
		}
	}

	for q, v := range map[string]string{
		`SELECT IFNULL(nom_lu, '') || '|' || IFNULL(nom_choisi, '') || '|' || port FROM connexions_declarees WHERE boitier_id = 1 AND type = 'ssh' AND adresse = '192.0.2.11'`:    "sw-nord-01||22",
		`SELECT IFNULL(nom_lu, '') || '|' || IFNULL(nom_choisi, '') || '|' || port FROM connexions_declarees WHERE boitier_id = 1 AND type = 'telnet' AND adresse = '192.0.2.50'`: "|pare-feu-nord|23",
		`SELECT IFNULL(nom_lu, '') || '|' || IFNULL(nom_choisi, '') || '|' || port FROM connexions_declarees WHERE boitier_id = 2 AND type = 'ssh' AND adresse = '198.51.100.21'`: "rt-sud-01||22",
		`SELECT IFNULL(nom_lu, '') || '|' || IFNULL(nom_lu_le, '') || '|' || IFNULL(nom_choisi, '') FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1'`:             "sw-nord-01|1795900000|",
		`SELECT COUNT(*) FROM ports_console WHERE nom_lu IS NULL AND nom_choisi IS NULL`:                                                                                          "4",
		`SELECT COUNT(*) FROM connexions_declarees WHERE ajoutee_le IS NULL OR retiree_le IS NOT NULL OR cle_hote IS NOT NULL`:                                                    "0",
		`SELECT COUNT(*) FROM connexions_declarees WHERE ajoutee_par IS NOT NULL AND nom_choisi IS NULL`:                                                                          "0",
	} {
		var got string
		if err := db.QueryRow(q).Scan(&got); err != nil || got != v {
			t.Errorf("%s : %q %v, attendu %q", q, got, err, v)
		}
	}

	// Aucune ligne source changée (colonnes de 0.6.1).
	for table, cols := range colonnes {
		got := contenu(t, db, table, cols)
		if table == "schema_migrations" {
			continue
		}
		if got != avant[table] {
			t.Errorf("table %s changée :\navant %s\naprès %s", table, avant[table], got)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}

	// Rejouée (reprise après coupure) : rien de plus, rien de changé.
	tout, _ := instantane(t, db)
	script, err := migrations.ReadFile("migrations/710_connexions.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), string(script)); err != nil {
		t.Fatal(err)
	}
	encore, _ := instantane(t, db)
	for table := range tout {
		if encore[table] != tout[table] {
			t.Errorf("rejouée : table %s changée", table)
		}
	}
}
