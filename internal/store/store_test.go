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

// TestSchemaJalon3 : profils réseau (un profil appartient à un site ou à
// un boîtier, jamais aux deux), colonnes d'état du boîtier, origine des
// sessions, connexions SSH.
func TestSchemaJalon3(t *testing.T) {
	ctx := context.Background()
	db, err := Ouvrir(ctx, filepath.Join(t.TempDir(), "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO sites(id, nom, cree_le) VALUES (1, 'Clinique Nord', 1)`,
		`INSERT INTO boitiers(id, nom, site_id) VALUES (4, 'Relais-04', 1)`,
		`INSERT INTO profils_reseau(site_id, nom, contenu, version, cree_le) VALUES (1, 'atelier', '{}', 1, 1)`,
		`INSERT INTO profils_reseau(boitier_id, nom, contenu, version, origine, cree_le) VALUES (4, 'atelier', '{}', 2, 'boitier', 1)`,
		`UPDATE boitiers SET profils_version = 2, profil_prevu = 'atelier', profil_actif = 'atelier', profil_etat = 'actif', profil_etat_le = 1,
			reglages_appliques = 7, reglages_erreur = NULL, cles_version = 3, cles_empreinte = 'x', wifi_ssid = 'Relais-04', wifi_source = 'hub',
			profils_empreinte = 'y' WHERE id = 4`,
		`INSERT INTO sessions_terminal(boitier_id, debut, origine, technicien) VALUES (4, 1, 'boitier', 'jdupont')`,
		`INSERT INTO connexions_ssh(boitier_id, utilisateur_id, empreinte, origine, action, quand, recu_le) VALUES (4, 7, 'SHA256:x', '192.0.2.40', 'entree', 1, 2)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO profils_reseau(nom, contenu, version, cree_le) VALUES ('orphelin', '{}', 1, 1)`,
		`INSERT INTO profils_reseau(site_id, boitier_id, nom, contenu, version, cree_le) VALUES (1, 4, 'les deux', '{}', 1, 1)`,
		`INSERT INTO profils_reseau(site_id, nom, contenu, version, cree_le) VALUES (1, 'atelier', '{}', 2, 1)`,
		`INSERT INTO profils_reseau(boitier_id, nom, contenu, version, origine, cree_le) VALUES (4, 'autre', '{}', 1, 'ailleurs', 1)`,
		`INSERT INTO sessions_terminal(boitier_id, debut, origine) VALUES (4, 1, 'ailleurs')`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("accepté à tort : %s", q)
		}
	}
	var origine string
	if err := db.QueryRowContext(ctx, `SELECT origine FROM sessions_terminal WHERE technicien IS NULL LIMIT 1`).Scan(&origine); err == nil {
		t.Fatalf("session inattendue d'origine %s", origine)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sessions_terminal(boitier_id, debut) VALUES (4, 2)`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT origine FROM sessions_terminal WHERE debut = 2`).Scan(&origine); err != nil || origine != "hub" {
		t.Fatalf("origine par défaut %q %v", origine, err)
	}
}

// TestSchemaJalon4 : exécutions d'outils, captures, rebonds SSH ; un
// type d'outil inconnu et un rebond sans utilisateur sont refusés.
func TestSchemaJalon4(t *testing.T) {
	ctx := context.Background()
	db, err := Ouvrir(ctx, filepath.Join(t.TempDir(), "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO boitiers(id, nom) VALUES (4, 'Relais-04')`,
		`INSERT INTO outils_executions(id, boitier_id, type, params, lance_par, lance_le) VALUES ('o-1', 4, 'capture', '{"interface":"eth0"}', 7, 1)`,
		`UPDATE outils_executions SET fini_le = 2, resultat = x'00', erreur = NULL WHERE id = 'o-1'`,
		`INSERT INTO captures(outil_id, boitier_id, nom, taille, sha256, chemin, recue_le) VALUES ('o-1', 4, 'eth0.pcapng', 10, 'ab', 'captures/1', 3)`,
		`INSERT INTO rebonds_ssh(utilisateur_id, boitier_id, empreinte, adresse, debut) VALUES (7, 4, 'SHA256:x', '192.0.2.40', 1)`,
		`UPDATE rebonds_ssh SET fin = 2, octets_entree = 10, octets_sortie = 20, raison_fin = 'cle_retiree'`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO outils_executions(id, boitier_id, type, lance_le) VALUES ('o-2', 4, 'rm', 1)`,
		`INSERT INTO outils_executions(id, boitier_id, type, lance_le) VALUES ('o-1', 4, 'ping', 1)`,
		`INSERT INTO rebonds_ssh(boitier_id, debut) VALUES (4, 1)`,
		`INSERT INTO captures(outil_id, nom) VALUES ('o-1', 'sans boitier')`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("accepté à tort : %s", q)
		}
	}
	var entree, sortie int64
	if err := db.QueryRowContext(ctx, `SELECT octets_entree, octets_sortie FROM rebonds_ssh`).Scan(&entree, &sortie); err != nil || entree != 10 || sortie != 20 {
		t.Fatalf("octets %d %d %v", entree, sortie, err)
	}
}
