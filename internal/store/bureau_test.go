package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"

	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

const migration800 = "800_site_par_defaut.sql"

// parDefaut returns the identifier and the name of the default site (0
// if none).
func parDefaut(t *testing.T, db *sql.DB) (int64, string) {
	t.Helper()
	var id int64
	var nom string
	err := db.QueryRow(`SELECT id, nom FROM sites WHERE par_defaut = 1`).Scan(&id, &nom)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return id, nom
}

// TestMigration800SurBase061: on an installed hub, the migration creates
// the default site in the first admin's language, puts the in-service
// box without a site into it (history kept), leaves the revoked box and
// everything else as is.
func TestMigration800SurBase061(t *testing.T) {
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	sitesAvant := compter(t, brute, `SELECT COUNT(*) FROM sites`)
	histAvant := compter(t, brute, `SELECT COUNT(*) FROM boitier_sites`)
	brute.Close()

	db := ouvrirJusqua(t, chemin, migration800)
	id, nom := parDefaut(t, db)
	if id == 0 || nom != "Bureau" {
		t.Fatalf("site par défaut %d %q", id, nom)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM sites`); n != sitesAvant+1 {
		t.Errorf("sites : %d, attendu %d", n, sitesAvant+1)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM sites WHERE par_defaut = 1`); n != 1 {
		t.Errorf("sites par défaut : %d", n)
	}
	var site sql.NullInt64
	if err := db.QueryRow(`SELECT site_id FROM boitiers WHERE id = 3`).Scan(&site); err != nil || site.Int64 != id {
		t.Errorf("relais-libre : site %v, %v", site, err)
	}
	// The revoked box keeps its site, the others too.
	if got := droits(t, db, `SELECT id, IFNULL(site_id, 0) FROM boitiers WHERE id <> 3 ORDER BY id`); got != "1:1 2:2 4:3" {
		t.Errorf("autres boîtiers : %q", got)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM boitiers WHERE site_id IS NULL AND revoque_le IS NULL`); n != 0 {
		t.Errorf("boîtiers en service sans site : %d", n)
	}
	// History: the row without a site is closed, an open row at Bureau is
	// added; no row lost.
	if n := compter(t, db, `SELECT COUNT(*) FROM boitier_sites`); n != histAvant+1 {
		t.Errorf("boitier_sites : %d, attendu %d", n, histAvant+1)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM boitier_sites WHERE boitier_id = 3 AND site_id IS NULL AND du = 1794400000 AND au IS NOT NULL`); n != 1 {
		t.Errorf("ligne sans site non close : %d", n)
	}
	if got := droits(t, db, `SELECT boitier_id, site_id FROM boitier_sites WHERE au IS NULL ORDER BY boitier_id`); got != "1:1 2:2 3:"+itoa(id)+" 4:3" {
		t.Errorf("lignes ouvertes : %q", got)
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}
}

func itoa(i int64) string { return strconv.FormatInt(i, 10) }

// TestMigration800NomDejaPris: a site is already called "Bureau": it is
// not hijacked (neither marked nor renamed); the default site takes the
// first free name, "Bureau 2".
func TestMigration800NomDejaPris(t *testing.T) {
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	executer(t, brute,
		`INSERT INTO sites (id, nom, cree_le) VALUES (10, 'bureau', 1), (11, 'Bureau 3', 1)`,
		`UPDATE boitiers SET site_id = 10 WHERE id = 2`)
	brute.Close()

	db, err := Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, nom := parDefaut(t, db)
	if nom != "Bureau 2" {
		t.Fatalf("site par défaut %d %q", id, nom)
	}
	if got := droits(t, db, `SELECT id, par_defaut FROM sites WHERE id IN (10, 11) ORDER BY id`); got != "10:0 11:0" {
		t.Errorf("sites existants marqués : %q", got)
	}
	var n string
	db.QueryRow(`SELECT nom FROM sites WHERE id = 10`).Scan(&n)
	if n != "bureau" {
		t.Errorf("site existant renommé : %q", n)
	}
	if got := droits(t, db, `SELECT id, site_id FROM boitiers WHERE id IN (2, 3) ORDER BY id`); got != "2:10 3:"+itoa(id) {
		t.Errorf("boîtiers : %q", got)
	}
}

// TestMigration800SansAucunSite: installed hub without any site, admin in
// English: the default site is called "Office" and receives the box. The
// migration's script is run on a database prepared up to 790.
func TestMigration800SansAucunSite(t *testing.T) {
	chemin := t.TempDir() + "/relais.db"
	storetest.Limiter(t, chemin, "790_archives.sql")
	db, err := Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	executer(t, db,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, langue, cree_le) VALUES
			(1, 'tech@example.test', 'T', 'technicien', 'x', 'es', 0), (2, 'a@example.test', 'A', 'admin', 'x', 'en', 0)`,
		`INSERT INTO boitiers (id, nom, cree_le) VALUES (1, 'relais-01', 5)`,
		`INSERT INTO boitier_sites (boitier_id, site_id, du) VALUES (1, NULL, 5)`)
	script, err := migrations.ReadFile("migrations/" + migration800)
	if err != nil {
		t.Fatal(err)
	}
	executer(t, db, string(script))
	id, nom := parDefaut(t, db)
	if nom != "Office" {
		t.Fatalf("site par défaut %d %q", id, nom)
	}
	if got := droits(t, db, `SELECT boitier_id, IFNULL(site_id, 0) FROM boitier_sites ORDER BY rowid`); got != "1:0 1:"+itoa(id) {
		t.Errorf("historique : %q", got)
	}
}

// TestBaseNeuveSansSiteParDefaut: a fresh database (no account) has no
// default site: it is born at installation (CreerSiteParDefaut).
func TestBaseNeuveSansSiteParDefaut(t *testing.T) {
	db, err := Ouvrir(context.Background(), t.TempDir()+"/relais.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n := compter(t, db, `SELECT COUNT(*) FROM sites`); n != 0 {
		t.Fatalf("sites : %d", n)
	}
	if _, err := SiteParDefaut(context.Background(), db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SiteParDefaut : %v", err)
	}
	executer(t, db, `INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Oficina', 0)`)
	id, err := CreerSiteParDefaut(context.Background(), db, "Oficina")
	if err != nil {
		t.Fatal(err)
	}
	if _, nom := parDefaut(t, db); nom != "Oficina 2" || id == 1 {
		t.Errorf("site créé %d %q", id, nom)
	}
	// Idempotent: a second call returns the same site.
	if id2, err := CreerSiteParDefaut(context.Background(), db, "Bureau"); err != nil || id2 != id {
		t.Errorf("second appel : %d, %v", id2, err)
	}
	if got, err := SiteParDefaut(context.Background(), db); err != nil || got != id {
		t.Errorf("SiteParDefaut : %d, %v", got, err)
	}
}

// TestSiteParDefautGardes: the default site cannot be deleted, its marker
// does not move, a second one cannot be created; it can be renamed.
func TestSiteParDefautGardes(t *testing.T) {
	db, _ := ouvrirBase061(t)
	id, _ := parDefaut(t, db)
	for _, q := range []string{
		`DELETE FROM sites WHERE id = ` + itoa(id),
		`UPDATE sites SET par_defaut = 0 WHERE id = ` + itoa(id),
		`UPDATE sites SET par_defaut = 1 WHERE id = 1`,
		`INSERT INTO sites (nom, cree_le, par_defaut) VALUES ('Autre', 0, 1)`,
	} {
		if _, err := db.Exec(q); err == nil {
			t.Errorf("%s : accepté", q)
		}
	}
	if _, nom := parDefaut(t, db); nom != "Bureau" {
		t.Errorf("site par défaut : %q", nom)
	}
	executer(t, db, `UPDATE sites SET nom = 'Atelier' WHERE id = `+itoa(id))
	if gotID, nom := parDefaut(t, db); gotID != id || nom != "Atelier" {
		t.Errorf("renommage : %d %q", gotID, nom)
	}
}

// TestSitesVisibles: the sites_visibles view adds the default site to the
// open sites of each account.
func TestSitesVisibles(t *testing.T) {
	db, _ := ouvrirBase061(t)
	id, _ := parDefaut(t, db)
	b := itoa(id)
	if got := droits(t, db, `SELECT DISTINCT utilisateur_id, site_id FROM sites_visibles ORDER BY 1, 2`); got != "1:"+b+" 2:"+b+" 3:1 3:2 3:"+b+" 4:"+b {
		t.Errorf("sites visibles : %q", got)
	}
	// sites_ouverts does not change: granted rights only.
	if got := droits(t, db, droitsOuverts); got != "3:1 3:2" {
		t.Errorf("sites ouverts : %q", got)
	}
}
