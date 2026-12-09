package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

// TestMigration970 : sur une base au schéma de la 960, l'adresse d'un
// équipement devient une de ses lignes (son port s'il n'en a qu'un, sinon
// une interface sans nom ; rien si elle y figure déjà), et chaque port
// d'un panneau prend son support. Aucune ligne n'est retirée ni changée
// hors de ces colonnes ; rouvrir la base ne rejoue rien.
func TestMigration970(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "relais.db")
	storetest.Construire(t, chemin, "960_modeles.sql")
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 1)`,
		`INSERT INTO site_reseaux (id, site_id, nom, vlan, sous_reseau, cree_le, modifie_le) VALUES (1, 1, 'Bureaux', 10, '192.0.2.0/24', 1, 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, adresse, ports, interfaces, support, cree_le, modifie_le) VALUES
			(1, 1, 'SW-A', 'switch', '192.0.2.2', 24, '[]', '', 1, 1),
			(2, 1, 'RT-A', 'routeur', '192.0.2.1', 4, '[{"nom":"LAN","adresse":"192.0.2.1"},{"nom":"OPT1","adresse":"198.51.100.1"}]', '', 1, 1),
			(3, 1, 'SRV-A', 'serveur', '', 2, '[]', '', 1, 1),
			(4, 1, 'cam-0001', 'camera', '192.0.2.50', 1, '[]', '', 1, 1),
			(5, 1, 'PP-CU', 'panneau', '', 4, '[]', '', 1, 1),
			(6, 1, 'PP-FS', 'panneau', '', 2, '[]', 'fibre-simplex', 1, 1),
			(7, 1, 'PP-FD', 'panneau', '', 3, '[]', 'fibre-duplex', 1, 1),
			(8, 1, 'RT-B', 'routeur', '10.0.0.1', 0, '[]', '', 1, 1)`,
		`UPDATE site_equipements SET autres_adresses = '10.0.9.1' WHERE id = 8`,
		// Caméra branchée sur le port 3 du switch ; panneau cuivre au port 2
		// libellé ; panneau duplex brassé à l'avant (switch, port 1) et à
		// l'arrière (prise).
		`INSERT INTO site_ports (equipement_id, numero, face, libelle, reseau_id, vers_equipement_id, vers_port, vers_face, vers_texte, connecteur, mode) VALUES
			(1, 3, 'avant', 'Cam hall', 1, 4, 1, 'avant', '', 'rj45', 'acces'),
			(4, 1, 'avant', 'eth0', NULL, 1, 3, 'avant', '', 'rj45', ''),
			(5, 2, 'avant', 'Bureau 2', NULL, NULL, NULL, NULL, '', '', ''),
			(1, 1, 'avant', 'Colonne', NULL, 7, 1, 'avant', '', 'sfp', 'trunk'),
			(7, 1, 'avant', 'Colonne B', NULL, 1, 1, 'avant', '', '', ''),
			(7, 1, 'arriere', '', NULL, NULL, NULL, NULL, 'Prise B1-01', '', '')`,
	} {
		if _, err := brute.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	avant, colonnes := instantane(t, brute)
	equipementsAvant := contenu(t, brute, "site_equipements", sauf(colonnes["site_equipements"], "interfaces"))
	brute.Close()

	db, err := Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	// Les colonnes d'avant : seules les interfaces du switch changent, et
	// les lignes de ports existantes restent (de nouvelles s'ajoutent).
	for table, cols := range colonnes {
		got := contenu(t, db, table, cols)
		switch table {
		case "schema_migrations":
			if !strings.HasPrefix(got, avant[table]) {
				t.Errorf("suivi des migrations changé")
			}
		case "site_ports":
			if !strings.HasPrefix(got, avant[table]) {
				t.Errorf("ports changés :\navant %s\naprès %s", avant[table], got)
			}
		case "site_equipements":
			if sans := contenu(t, db, table, sauf(cols, "interfaces")); sans != equipementsAvant {
				t.Errorf("équipements changés :\navant %s\naprès %s", equipementsAvant, sans)
			}
		default:
			if got != avant[table] {
				t.Errorf("table %s changée", table)
			}
		}
	}
	lire := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := db.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
		return v
	}
	for id, attendu := range map[int]string{
		1: `[{"nom":"","adresse":"192.0.2.2"}]`,                                            // adresse seule : une interface
		2: `[{"nom":"LAN","adresse":"192.0.2.1"},{"nom":"OPT1","adresse":"198.51.100.1"}]`, // déjà parmi ses interfaces
		3: `[]`,                                                                            // sans adresse
		4: `[]`,                                                                            // sur son port
		8: `[]`,                                                                            // laissée à la reprise des autres adresses
	} {
		if v := lire(`SELECT interfaces FROM site_equipements WHERE id = ?`, id); v != attendu {
			t.Errorf("interfaces de %d : %s, attendu %s", id, v, attendu)
		}
	}
	if v := lire(`SELECT adresse || '|' || libelle || '|' || vers_equipement_id || ':' || vers_port FROM site_ports WHERE equipement_id = 4 AND numero = 1 AND face = 'avant'`); v != "192.0.2.50|eth0|1:3" {
		t.Errorf("port de la caméra : %s", v)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM site_ports WHERE adresse != ''`); n != 1 {
		t.Errorf("%d ports adressés", n)
	}
	for q, n := range map[string]int{
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 5 AND face = 'avant' AND support = 'rj45'`:                                             4,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 5 AND numero = 2 AND libelle = 'Bureau 2'`:                                             1,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 6 AND face = 'avant' AND support = 'fibre-simplex'`:                                    2,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 7 AND face = 'avant' AND support = 'fibre-duplex'`:                                     3,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 7 AND numero = 1 AND face = 'avant' AND vers_equipement_id = 1 AND vers_port = 1`:      1,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 7 AND numero = 1 AND face = 'arriere' AND vers_texte = 'Prise B1-01' AND support = ''`: 1,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id IN (1, 2, 3, 4, 8) AND support != ''`:                                                    0,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id IN (5, 6, 7) AND numero > (SELECT ports FROM site_equipements WHERE id = equipement_id)`: 0,
		`SELECT COUNT(*) FROM pragma_foreign_key_check`:                                                                                               0,
	} {
		if got := compter(t, db, q); got != n {
			t.Errorf("%s : %d, attendu %d", q, got, n)
		}
	}
	// Un support inconnu est refusé.
	if _, err := db.Exec(`UPDATE site_ports SET support = 'coax' WHERE equipement_id = 5 AND numero = 1`); err == nil {
		t.Error("support inconnu accepté")
	}
	migree, _ := instantane(t, db)
	db.Close()

	// Rouvrir : la 970 est suivie une fois, rien ne bouge.
	db, err = Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n := compter(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = '970_site_ports_adresses.sql'`); n != 1 {
		t.Fatalf("970 suivie %d fois", n)
	}
	if rouverte, _ := instantane(t, db); len(rouverte) != len(migree) {
		t.Fatal("tables changées à la réouverture")
	} else {
		for table, c := range migree {
			if rouverte[table] != c {
				t.Errorf("table %s changée à la réouverture", table)
			}
		}
	}
}

// sauf rend cols sans la colonne c.
func sauf(cols []string, c string) []string {
	var l []string
	for _, x := range cols {
		if x != c {
			l = append(l, x)
		}
	}
	return l
}
