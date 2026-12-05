package store

import (
	"context"
	"path/filepath"
	"testing"
)

// TestSchemaJalon6 : équipements (colonnes ajoutées, connexions,
// candidats, instantanés), configurations et opérations ; les valeurs
// hors liste et les doublons sont refusés ; les équipements du jalon 5
// gardent leurs colonnes.
func TestSchemaJalon6(t *testing.T) {
	ctx := context.Background()
	// configs est renommée par 720 : la base s'arrête avant.
	db := ouvrirJusqua(t, filepath.Join(t.TempDir(), "relais.db"), "630_operations.sql")
	for _, q := range []string{
		`INSERT INTO sites(id, nom) VALUES (1, 'Clinique Nord')`,
		`INSERT INTO boitiers(id, nom, site_id) VALUES (4, 'Relais-04', 1)`,
		`INSERT INTO scripts(id, slug, nom, version, public) VALUES (9, 'mise-a-jour-ios', 'Mise à jour IOS', '1.0.0', 'client')`,
		// Colonnes du jalon 5, puis celles du jalon 6.
		`INSERT INTO equipements(id, serie, nom, modele, version, adresse_gestion, source, connexions_json, boitier_id, port_id, site_id, vu_le)
			VALUES (1, 'FOC1234X567', 'sw-accueil', 'WS-C2960X-24PS-L', '15.2(7)E9', '192.0.2.2', 'console', '[]', 4, 'console1', 1, 1)`,
		`UPDATE equipements SET famille = 'cisco-ios', plateforme = 'C2960X', rommon = '15.2(7r)E1', mode = 'bundle', premiere_vue = 1 WHERE id = 1`,
		`INSERT INTO equipement_connexions(equipement_id, type, boitier_id, port_id, source, declaree, vu_le) VALUES (1, 'console', 4, 'console1', 'console', 1, 1)`,
		`INSERT INTO equipement_connexions(equipement_id, type, boitier_id, adresse, source, vu_le) VALUES (1, 'ssh', 4, '192.0.2.2', 'scan', 1)`,
		`INSERT INTO equipement_connexions(equipement_id, type, boitier_id, adresse, source, vu_le) VALUES (1, 'telnet', 4, '192.0.2.2', 'scan', 1)`,
		`INSERT INTO candidats(id, site_id, boitier_id, adresse, mac, fabricant, banniere, nom, source, vu_le) VALUES (1, 1, 4, '192.0.2.9', 'aa:bb:cc:00:11:22', 'Cisco', 'SSH-2.0-Cisco-1.25', '', 'scan', 1)`,
		`INSERT INTO candidats(site_id, boitier_id, adresse, nom, source, vu_le, ajoute_par) VALUES (1, 4, '192.0.2.10', 'imprimante', 'manuel', 1, 1)`,
		`UPDATE candidats SET equipement_id = 1 WHERE id = 1`,
		`INSERT INTO equipement_interfaces(equipement_id, nom, etat, mode, vlan, poe, description, lu_le) VALUES (1, 'Gi1/0/1', 'up', 'acces', '10', 'oui', 'Bureau 12', 1)`,
		`INSERT INTO equipement_interfaces(equipement_id, nom, etat, lu_le) VALUES (1, 'Gi1/0/1', 'down', 2)`,
		`INSERT INTO equipement_vlans(equipement_id, id, nom, lu_le) VALUES (1, 10, 'Voix', 1), (1, 10, 'Voix', 2)`,
		`INSERT INTO equipement_voisins(equipement_id, nom, modele, adresse, port_local, port_distant, protocole, lu_le) VALUES (1, 'sw-etage2', 'C2960X', '192.0.2.12', 'Gi1/0/48', 'Gi1/0/1', 'cdp', 1)`,
		`INSERT INTO stockages(equipement_id, fs, total, libre, lu_le) VALUES (1, 'flash:', 128000000, 64000000, 1)`,
		`INSERT INTO equipement_fichiers(equipement_id, fs, nom, taille, etat, lu_le) VALUES (1, 'flash:', 'c2960x.bin', 26476544, 'en_service', 1)`,
		`INSERT INTO configs(id, equipement_id, serie, site_id, boitier_id, type, nom, chemin, sha256, taille, execution_id, origine, recue_le)
			VALUES (1, 1, 'FOC1234X567', 1, 4, 'running', 'running-config', 'configs/1.rlv', 'ab', 10, 'h-1', 'script', 1)`,
		`INSERT INTO configs(boitier_id, type, chemin, sha256, origine, recue_le, a_classer) VALUES (4, 'autre', 'configs/2.rlv', 'cd', 'tftp', 2, 1)`,
		`UPDATE configs SET revue_le = 3 WHERE id = 1`,
		`INSERT INTO operations(id, boitier_id, site_id, equipement_id, connexion, script_id, params, identifiant_id, liberer_flash, titre, preparee_par, preparee_le, jusqua)
			VALUES (1, 4, 1, 1, 'console:console1', 9, '{}', NULL, 1, 'Mise à jour', 1, 1, 604801)`,
		`UPDATE operations SET envoyee_le = 2, lancee_le = 3, execution_id = 'h-2', terminee_le = 4, resultat = 'ok' WHERE id = 1`,
		`INSERT INTO executions(id, boitier_id, origine, declencheur, etat) VALUES ('h-2', 4, 'hub', 'client', 'ok')`,
		`INSERT INTO executions(id, boitier_id, origine, declencheur, etat) VALUES ('h-3', 4, 'hub', 'systeme', 'ok')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	for _, q := range []string{
		// Une connexion par (équipement, type, port, adresse).
		`INSERT INTO equipement_connexions(equipement_id, type, boitier_id, port_id) VALUES (1, 'console', 4, 'console1')`,
		`INSERT INTO equipement_connexions(equipement_id, type, adresse) VALUES (1, 'ssh', '192.0.2.2')`,
		`INSERT INTO equipement_connexions(equipement_id, type) VALUES (1, 'http')`,
		`INSERT INTO equipement_connexions(type) VALUES ('ssh')`,
		`INSERT INTO candidats(site_id, adresse, source) VALUES (1, '192.0.2.11', 'devine')`,
		`INSERT INTO candidats(site_id, source) VALUES (1, 'scan')`,
		`INSERT INTO equipement_fichiers(equipement_id, fs, nom, etat) VALUES (1, 'flash:', 'x.bin', 'supprime')`,
		`INSERT INTO configs(boitier_id, type, chemin, sha256, origine, recue_le) VALUES (4, 'vlan', 'c', 'ab', 'script', 1)`,
		`INSERT INTO configs(boitier_id, type, chemin, sha256, origine, recue_le) VALUES (4, 'running', 'c', 'ab', 'ftp', 1)`,
		`INSERT INTO configs(boitier_id, type, sha256, origine, recue_le) VALUES (4, 'running', 'ab', 'script', 1)`,
		`INSERT INTO operations(boitier_id, script_id) VALUES (4, 9)`,
		`INSERT INTO operations(script_id, jusqua) VALUES (9, 1)`,
		`INSERT INTO executions(id, boitier_id, origine, declencheur, etat) VALUES ('h-4', 4, 'hub', 'cron', 'ok')`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("accepté à tort : %s", q)
		}
	}
	var candidat, declaree int
	if err := db.QueryRowContext(ctx, `SELECT candidat FROM equipements WHERE id = 1`).Scan(&candidat); err != nil || candidat != 0 {
		t.Fatalf("candidat par défaut %d %v", candidat, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT declaree FROM equipement_connexions WHERE type = 'ssh'`).Scan(&declaree); err != nil || declaree != 0 {
		t.Fatalf("une connexion découverte n'est pas déclarée par défaut : %d %v", declaree, err)
	}
}
