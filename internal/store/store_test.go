package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestOuvrirAppliqueMigrations(t *testing.T) {
	ctx := context.Background()
	chemin := filepath.Join(t.TempDir(), "relais.db")

	db, err := Ouvrir(ctx, chemin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sites(nom, cree_le) VALUES ('Clinique Nord', 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// Une seconde ouverture ne rejoue rien : la ligne posée reste, et rien n'est dupliqué.
	db, err = Ouvrir(ctx, chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d sites, 1 attendu", n)
	}
	rows, err := db.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var versions []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, v)
	}
	// Les tâches suivantes ajoutent leurs migrations : 001 reste la première.
	if len(versions) == 0 || versions[0] != "001_schema.sql" {
		t.Fatalf("schema_migrations = %v", versions)
	}
}

func TestOuvrirPragmas(t *testing.T) {
	ctx := context.Background()
	db, err := Ouvrir(ctx, filepath.Join(t.TempDir(), "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	var fk, attente int
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&attente); err != nil {
		t.Fatal(err)
	}
	if strings.ToLower(mode) != "wal" || fk != 1 || attente != 5000 {
		t.Fatalf("journal_mode=%s foreign_keys=%d busy_timeout=%d", mode, fk, attente)
	}
}

func TestHashJeton(t *testing.T) {
	// SHA-256("abc")
	if got := HashJeton("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("got %s", got)
	}
}

func TestLireReglage(t *testing.T) {
	ctx := context.Background()
	db, err := Ouvrir(ctx, filepath.Join(t.TempDir(), "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	v, chiffre, err := LireReglage(ctx, db, "wifi_nom")
	if err != nil || v != nil || chiffre {
		t.Fatalf("absent : %q %v %v", v, chiffre, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO reglages(cle, valeur, chiffre) VALUES ('wifi_mdp', x'0102', 1)`); err != nil {
		t.Fatal(err)
	}
	v, chiffre, err = LireReglage(ctx, db, "wifi_mdp")
	if err != nil || string(v) != "\x01\x02" || !chiffre {
		t.Fatalf("présent : %q %v %v", v, chiffre, err)
	}
}
