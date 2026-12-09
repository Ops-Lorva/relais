package sauvegardes

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

// TestSauvegardeApresMigration970 : une base écrite au schéma de la 960
// puis migrée (adresses sur les ports, support par port de panneau) se
// sauvegarde et se restaure avec ses lignes converties.
func TestSauvegardeApresMigration970(t *testing.T) {
	ctx := context.Background()
	donnees := t.TempDir()
	chemin := filepath.Join(donnees, "relais.db")
	storetest.Construire(t, chemin, "960_modeles.sql")
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, adresse, ports, support, cree_le, modifie_le) VALUES
			(1, 1, 'cam-0001', 'camera', '192.0.2.50', 1, '', 1, 1),
			(2, 1, 'PP-FD', 'panneau', '', 2, 'fibre-duplex', 1, 1),
			(3, 1, 'SW-A', 'switch', '192.0.2.2', 8, '', 1, 1)`,
		`INSERT INTO site_ports (equipement_id, numero, face, vers_equipement_id, vers_port, vers_face) VALUES
			(2, 1, 'avant', 3, 1, 'avant'), (3, 1, 'avant', 2, 1, 'avant')`,
	} {
		if _, err := brute.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	brute.Close()
	db, err := store.Ouvrir(ctx, chemin)
	if err != nil {
		t.Fatal(err)
	}
	cles, err := chiffrement.NouveauTrousseau(apptest.CleTest)
	if err != nil {
		t.Fatal(err)
	}
	d := &app.Deps{DB: db, Cles: cles, Evenements: evenements.NouveauBus(),
		Cfg: app.Config{Donnees: donnees, Sauvegardes: t.TempDir(), SourceCle: "env", Cle: apptest.CleTest}}
	a, err := Creer(ctx, d, Systeme)
	if err != nil {
		t.Fatal(err)
	}
	// Changé après la sauvegarde : la restauration le défait.
	if _, err := db.Exec(`UPDATE site_ports SET adresse = '' WHERE equipement_id = 1`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if _, err := Restaurer(ctx, d.Cfg, filepath.Join(d.Cfg.Sauvegardes, a.Nom), "", true, instantRestauration); err != nil {
		t.Fatal(err)
	}
	db, err = store.Ouvrir(ctx, chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for q, n := range map[string]int{
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '970_site_ports_adresses.sql'`:                                      1,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND numero = 1 AND adresse = '192.0.2.50'`:                         1,
		`SELECT COUNT(*) FROM site_equipements WHERE id = 3 AND interfaces = '[{"nom":"","adresse":"192.0.2.2"}]'`:                  1,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND face = 'avant' AND support = 'fibre-duplex'`:                   2,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND numero = 1 AND vers_equipement_id = 3 AND vers_port = 1`:       1,
		`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 3 AND numero = 1 AND vers_equipement_id = 2 AND vers_face = 'avant'`: 1,
	} {
		var got int
		if err := db.QueryRow(q).Scan(&got); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
		if got != n {
			t.Errorf("%s : %d, attendu %d", q, got, n)
		}
	}
}
