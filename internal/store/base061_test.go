package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/Ops-Lorva/relais/internal/chiffrement"
)

// Base témoin 0.6.1 (scripts/base-061.sh) : schéma d'un hub 0.6.1 et
// données neutres, sur lesquels chaque migration de la 0.7 est testée.
const (
	sqlBase061     = "testdata/base-0.6.1.sql"
	donneesBase061 = "testdata/donnees-0.6.1"
	// derniereMigration061 est la dernière migration du hub 0.6.1.
	derniereMigration061 = "635_depots_type.sql"
	// dateMigrations061 est la date d'application écrite par le script.
	dateMigrations061 = 1796083200
)

// chargerBase061 écrit la base témoin dans t.TempDir(), sans appliquer de
// migration, et y copie les fichiers de données (configs/<id>.rlv) ; rend
// le chemin de la base et le dossier de données.
func chargerBase061(t *testing.T) (chemin, dossier string) {
	t.Helper()
	dossier = t.TempDir()
	chemin = filepath.Join(dossier, "relais.db")
	script, err := os.ReadFile(sqlBase061)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(script)); err != nil {
		db.Close()
		t.Fatalf("%s : %v", sqlBase061, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// La clé de test reste dans testdata : seules les configurations sont
	// copiées.
	if err := os.CopyFS(filepath.Join(dossier, "configs"), os.DirFS(filepath.Join(donneesBase061, "configs"))); err != nil {
		t.Fatal(err)
	}
	return chemin, dossier
}

// ouvrirBase061 ouvre la base témoin par Ouvrir (migrations postérieures à
// la 0.6.1 appliquées) ; rend la base et le dossier de données.
func ouvrirBase061(t *testing.T) (*sql.DB, string) {
	t.Helper()
	chemin, dossier := chargerBase061(t)
	db, err := Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, dossier
}

// ouvrirJusqua ouvre la base de chemin par Ouvrir en n'appliquant que
// les migrations jusqu'à version comprise : les suivantes sont notées
// appliquées avant l'ouverture. Sert au test d'une migration dont les
// suivantes changent les mêmes tables.
func ouvrirJusqua(t *testing.T, chemin, version string) *sql.DB {
	t.Helper()
	noms, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	for _, nom := range noms {
		if v := nom[len("migrations/"):]; v > version {
			if _, err := brute.Exec(`INSERT INTO schema_migrations (version, appliquee_le) VALUES (?, 0)`, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	brute.Close()
	db, err := Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// cleBase061 rend le trousseau de la clé de test de la base témoin.
func cleBase061(t *testing.T) *chiffrement.Trousseau {
	t.Helper()
	cle, _, err := chiffrement.ChargerCle("", filepath.Join(donneesBase061, "cle-test.txt"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := chiffrement.NouveauTrousseau(cle)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// compter rend le résultat d'une requête COUNT(*).
func compter(t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s : %v", q, err)
	}
	return n
}

// TestBase061Ouvrable : la base témoin porte les migrations du hub 0.6.1,
// s'ouvre sans en rejouer aucune (seules les migrations postérieures
// s'appliquent), garde ses lignes, ses clés étrangères tiennent ; ses
// configurations et valeurs scellées s'ouvrent avec la clé de test.
func TestBase061Ouvrable(t *testing.T) {
	chemin, dossier := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	avant := map[string]int64{}
	rows, err := brute.Query(`SELECT version, appliquee_le FROM schema_migrations`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v string
		var le int64
		if err := rows.Scan(&v, &le); err != nil {
			t.Fatal(err)
		}
		avant[v] = le
	}
	rows.Close()
	brute.Close()

	// La base porte exactement les migrations embarquées jusqu'à 0.6.1.
	noms, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	var attendues []string
	for _, n := range noms {
		if v := n[len("migrations/"):]; v <= derniereMigration061 {
			attendues = append(attendues, v)
		}
	}
	if len(avant) != len(attendues) || len(attendues) != 19 {
		t.Fatalf("migrations de la base témoin : %d, embarquées jusqu'à %s : %d", len(avant), derniereMigration061, len(attendues))
	}
	for _, v := range attendues {
		if _, ok := avant[v]; !ok {
			t.Fatalf("migration %s absente de la base témoin", v)
		}
	}

	db, err := Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err = db.Query(`SELECT version, appliquee_le FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	var nouvelles []string
	for rows.Next() {
		var v string
		var le int64
		if err := rows.Scan(&v, &le); err != nil {
			t.Fatal(err)
		}
		if _, ok := avant[v]; ok {
			if le != dateMigrations061 {
				t.Errorf("migration 0.6.1 %s rejouée (%d)", v, le)
			}
			continue
		}
		if v <= derniereMigration061 {
			t.Errorf("migration %s appliquée sur une base 0.6.1", v)
		}
		nouvelles = append(nouvelles, v)
	}
	rows.Close()
	if !sort.StringsAreSorted(nouvelles) {
		t.Errorf("migrations nouvelles hors ordre : %v", nouvelles)
	}

	for q, n := range map[string]int{
		`SELECT COUNT(*) FROM sites`:                                                                                     3,
		`SELECT COUNT(*) FROM utilisateurs`:                                                                              4,
		`SELECT COUNT(*) FROM utilisateurs WHERE role = 'admin'`:                                                         1,
		`SELECT COUNT(*) FROM utilisateurs WHERE actif = 0`:                                                              1,
		`SELECT COUNT(*) FROM utilisateurs WHERE tous_sites = 0`:                                                         1,
		`SELECT COUNT(*) FROM utilisateur_sites`:                                                                         2,
		`SELECT COUNT(*) FROM boitiers`:                                                                                  4,
		`SELECT COUNT(*) FROM boitiers WHERE site_id IS NULL`:                                                            1,
		`SELECT COUNT(*) FROM boitiers WHERE revoque_le IS NOT NULL`:                                                     1,
		`SELECT COUNT(*) FROM ports_console`:                                                                             5,
		`SELECT COUNT(*) FROM ports_console WHERE nom = ''`:                                                              0,
		`SELECT COUNT(*) FROM equipements`:                                                                               5,
		`SELECT COUNT(*) FROM equipements WHERE boitier_id = 1 AND port_id = 'console1'`:                                 1,
		`SELECT COUNT(*) FROM equipement_connexions WHERE declaree = 1 AND boitier_id IS NOT NULL AND type <> 'console'`: 3,
		`SELECT COUNT(*) FROM equipement_connexions WHERE declaree = 1 AND boitier_id IS NULL`:                           1,
		`SELECT COUNT(*) FROM candidats WHERE source = 'manuel' AND retire_le IS NULL`:                                   2,
		`SELECT COUNT(*) FROM configs`:                                                                                   6,
		`SELECT COUNT(*) FROM configs WHERE a_classer = 1`:                                                               1,
		`SELECT COUNT(*) FROM configs WHERE site_id IS NULL`:                                                             1,
		`SELECT COUNT(DISTINCT site_id) FROM configs`:                                                                    2,
		`SELECT COUNT(*) FROM configs WHERE equipement_id = 1`:                                                           2,
		`SELECT COUNT(*) FROM identifiants`:                                                                              6,
		`SELECT COUNT(DISTINCT portee) FROM identifiants`:                                                                4,
		`SELECT COUNT(*) FROM identifiants WHERE portee = 'global'`:                                                      2,
		// Global 1 : exécutions de deux sites, opération en attente.
		`SELECT COUNT(DISTINCT site_id) FROM executions WHERE identifiant_id = 1`:                                2,
		`SELECT COUNT(*) FROM operations WHERE identifiant_id = 1 AND envoyee_le IS NULL AND annulee_le IS NULL`: 1,
		`SELECT COUNT(*) FROM executions WHERE identifiant_id = 2`:                                               0,
		`SELECT COUNT(*) FROM operations WHERE identifiant_id = 2`:                                               0,
		`SELECT COUNT(*) FROM executions`:                                                                        7,
		`SELECT COUNT(*) FROM operations`:                                                                        2,
		`SELECT COUNT(*) FROM webhooks WHERE langue IN ('fr', 'en')`:                                             2,
		`SELECT COUNT(DISTINCT langue) FROM webhooks`:                                                            2,
		`SELECT COUNT(*) FROM reglages WHERE cle = 'sauvegarde_intervalle_h' AND CAST(valeur AS TEXT) = '12'`:    1,
	} {
		if got := compter(t, db, q); got != n {
			t.Errorf("%s : %d, attendu %d", q, got, n)
		}
	}
	if n := compter(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d lignes", n)
	}
	var integrite string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrite); err != nil || integrite != "ok" {
		t.Errorf("integrity_check : %q %v", integrite, err)
	}

	cles := cleBase061(t)
	var temoin []byte
	if err := db.QueryRow(`SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin); err != nil {
		t.Fatal(err)
	}
	if err := cles.VerifierTemoin(temoin); err != nil {
		t.Fatalf("témoin : %v", err)
	}
	var mdp, url []byte
	if err := db.QueryRow(`SELECT mdp FROM identifiants WHERE id = 1`).Scan(&mdp); err != nil {
		t.Fatal(err)
	}
	if clair, err := cles.Ouvrir(mdp); err != nil || string(clair) != "MotDePasse-Global-1" {
		t.Errorf("identifiant 1 : %q %v", clair, err)
	}
	if err := db.QueryRow(`SELECT url FROM webhooks WHERE id = 2`).Scan(&url); err != nil {
		t.Fatal(err)
	}
	if clair, err := cles.Ouvrir(url); err != nil || string(clair) != "https://hooks.example.com/json/test-en" {
		t.Errorf("webhook 2 : %q %v", clair, err)
	}

	rows, err = db.Query(`SELECT id, chemin, sha256, taille FROM configs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, taille int64
		var c, sha string
		if err := rows.Scan(&id, &c, &sha, &taille); err != nil {
			t.Fatal(err)
		}
		scelle, err := os.ReadFile(filepath.Join(dossier, filepath.FromSlash(c)))
		if err != nil {
			t.Fatalf("config %d : %v", id, err)
		}
		clair, err := cles.Ouvrir(scelle)
		if err != nil {
			t.Fatalf("config %d : %v", id, err)
		}
		s := sha256.Sum256(clair)
		if hex.EncodeToString(s[:]) != sha || int64(len(clair)) != taille {
			t.Errorf("config %d : sha256 ou taille du clair différents de la ligne", id)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
