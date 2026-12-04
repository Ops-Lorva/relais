package store

import (
	"context"
	"path/filepath"
	"testing"
)

// TestSchemaJalon5 : clés de publication, signatures, publications,
// coffre, exécutions et fichiers déposés, mises à jour de l'agent,
// dossiers par site ; les valeurs hors liste et les doublons sont refusés.
func TestSchemaJalon5(t *testing.T) {
	ctx := context.Background()
	db, err := Ouvrir(ctx, filepath.Join(t.TempDir(), "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO sites(id, nom) VALUES (1, 'Clinique Nord'), (2, 'Mairie')`,
		`INSERT INTO boitiers(id, nom, site_id) VALUES (4, 'Relais-04', 1)`,
		`UPDATE boitiers SET scripts_version = 3, scripts_empreinte = 'ab', confiance = '{"cles":["0123456789abcdef"],"refusee":""}', version_cible = '0.5.1' WHERE id = 4`,
		`INSERT INTO scripts(id, slug, nom, version, public) VALUES (9, 'diagnostic', 'Diagnostic', '1.0.0', 'client')`,
		`INSERT INTO cles_publication(id, publique, privee, kdf, cree_par, cree_le) VALUES ('0123456789abcdef', 'cHVi', x'00', 'argon2id$m=65536,t=3,p=1$c2Vs', 1, 1)`,
		`INSERT INTO cles_publication(id, publique, cree_par, cree_le, rotation_signature, rotation_par) VALUES ('fedcba9876543210', 'cHVi2', 1, 2, 'c2ln', '0123456789abcdef')`,
		`INSERT INTO signatures(type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_par, signe_le) VALUES ('script', 9, '0123456789abcdef', 'ab', 'c2ln', 0, 1, 1)`,
		`INSERT INTO publications(script_id, cible, publie_par, publie_le) VALUES (9, 'tous', 1, 1)`,
		`INSERT INTO publications(script_id, cible, publie_par, publie_le) VALUES (9, '{"sites":[1],"boitiers":[4]}', 1, 2)`,
		`INSERT INTO identifiants(id, nom, utilisateur, mdp, portee, site_id, cree_par, cree_le) VALUES (3, 'Switches Nord', x'01', x'02', 'site', 1, 1, 1)`,
		`INSERT INTO identifiants(nom, mdp, portee, boitier_id, port_id, cree_par, cree_le) VALUES ('Console 1', x'02', 'port', 4, 'console1', 1, 1)`,
		`INSERT INTO executions(id, boitier_id, site_id, script_id, slug, version, lance_par, origine, params, identifiant_id, connexion, destination, etat, debut)
			VALUES ('x-1', 4, 1, 9, 'diagnostic', '1.0.0', 1, 'hub', '{}', 3, 'console:console1', 'site', 'preparation', 1)`,
		`UPDATE executions SET etat = 'encours', etapes = '[]' WHERE id = 'x-1'`,
		`UPDATE executions SET etat = 'ok', fin = 2, code = 0, sortie = 'executions/x-1.rlv' WHERE id = 'x-1'`,
		`INSERT INTO executions(id, boitier_id, slug, version, local, technicien, origine, etat, debut) VALUES ('l-1', 4, 'perso', '0.1.0', 1, 'lea', 'web', 'echec', 1)`,
		`INSERT INTO dossiers(id, nom) VALUES (20, 'Clinique Nord')`,
		// Dossier du site : racine sans nom propre, même nom qu'un dossier
		// de la bibliothèque permis dans un autre arbre.
		`INSERT INTO dossiers(id, nom, site_id) VALUES (30, '', 1)`,
		`INSERT INTO dossiers(id, nom, site_id) VALUES (31, '', 2)`,
		`INSERT INTO dossiers(id, parent_id, nom, site_id) VALUES (32, 30, 'Rapports', 1)`,
		`INSERT INTO dossiers(id, parent_id, nom, site_id) VALUES (33, 31, 'Rapports', 2)`,
		`INSERT INTO fichiers(id, dossier_id, nom) VALUES (40, 32, 'decouverte.md')`,
		`INSERT INTO depots(execution_id, boitier_id, nom, taille, sha256, chemin, destination, fichier_id, recu_le) VALUES ('x-1', 4, 'decouverte.md', 10, 'ab', 'depots/1.rlv', 'site', 40, 3)`,
		`INSERT INTO majs_agent(version, arch, sha256, taille, chemin, origine, ajoute_par, ajoute_le) VALUES ('0.5.1', 'arm64', 'ab', 10, 'agent/1.rlv', 'github', 1, 1)`,
		`INSERT INTO deploiements(id, version, politique, lance_par, lance_le) VALUES (1, '0.5.1', 'auto', 1, 1)`,
		`INSERT INTO deploiement_boitiers(deploiement_id, boitier_id, etat, maj_le) VALUES (1, 4, 'attente', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO cles_publication(id, publique) VALUES ('0123456789abcdef', 'autre')`,
		`INSERT INTO cles_publication(id) VALUES ('sans-publique')`,
		`INSERT INTO signatures(type, objet_id, cle_id, charge_sha256, signature, hors_ligne) VALUES ('config', 9, 'k', 'ab', 's', 0)`,
		`INSERT INTO publications(cible) VALUES ('tous')`,
		`INSERT INTO identifiants(nom, portee) VALUES ('x', 'monde')`,
		`INSERT INTO identifiants(portee) VALUES ('global')`,
		`INSERT INTO executions(id, boitier_id, origine, etat) VALUES ('x-2', 4, 'cron', 'ok')`,
		`INSERT INTO executions(id, boitier_id, origine, etat) VALUES ('x-2', 4, 'hub', 'perdue')`,
		`INSERT INTO executions(id, origine, etat) VALUES ('x-3', 'hub', 'ok')`,
		`INSERT INTO depots(execution_id, boitier_id, nom) VALUES ('x-1', 4, 'decouverte.md')`,
		`INSERT INTO majs_agent(version, arch, sha256) VALUES ('0.5.1', 'arm64', 'cd')`,
		`INSERT INTO deploiement_boitiers(deploiement_id, boitier_id) VALUES (1, 4)`,
		// Une seule racine par site ; noms uniques par dossier parent, dans
		// la bibliothèque comme dans l'arbre d'un site.
		`INSERT INTO dossiers(nom, site_id) VALUES ('', 1)`,
		`INSERT INTO dossiers(parent_id, nom, site_id) VALUES (30, 'Rapports', 1)`,
		`INSERT INTO dossiers(nom) VALUES ('Clinique Nord')`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("accepté à tort : %s", q)
		}
	}
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT scripts_version FROM boitiers WHERE id = 4`).Scan(&version); err != nil || version != 3 {
		t.Fatalf("scripts_version %d %v", version, err)
	}
	if err := db.QueryRowContext(ctx, `INSERT INTO boitiers(id, nom) VALUES (5, 'Relais-05') RETURNING scripts_version`).Scan(&version); err != nil || version != 0 {
		t.Fatalf("scripts_version par défaut %d %v", version, err)
	}
}
