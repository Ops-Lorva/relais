package configs

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Banc : deux sites, un boîtier par site ; sw-etage2 (FOC1) sur la
// console1 du boîtier 1, sw-est (FOC2) au site 2 joint en SSH ; Léa
// technicienne du site 1, Marc du site 2, Bruno admin.
func preparer(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, jeton_hash) VALUES (1, 'Relais-01', 1, '` + store.HashJeton("jeton-1") + `'),
			(2, 'Relais-02', 2, '` + store.HashJeton("jeton-2") + `')`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le, tous_sites, langue) VALUES
			(1, 'lea@example.test', 'Léa', 'technicien', 'x', 0, 0, 'fr'),
			(2, 'marc@example.test', 'Marc', 'technicien', 'x', 0, 0, 'fr'),
			(3, 'bruno@example.test', 'Bruno', 'admin', 'x', 0, 1, 'fr')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (1, 1), (2, 2)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (1, 'console1', 'sw-etage2')`,
		`INSERT INTO equipements (id, serie, nom, modele, adresse_gestion, boitier_id, site_id) VALUES
			(10, 'FOC1', 'sw-etage2', 'C9200', '192.0.2.10', 1, 1),
			(11, 'FOC2', 'sw-est', 'C9200', '198.51.100.2', 2, 2),
			(12, 'FOC3', 'sw-accueil', 'C9200', '192.0.2.11', 1, 1)`,
		`INSERT INTO equipement_connexions (equipement_id, type, boitier_id, port_id, source, declaree) VALUES (10, 'console', 1, 'console1', 'console', 1)`,
		`INSERT INTO executions (id, boitier_id, site_id, slug, version, origine, connexion, etat, debut) VALUES
			('h-0000000000000001', 1, 1, 'sauvegarde', '1.0.0', 'hub', 'console:console1', 'ok', 1),
			('h-0000000000000002', 2, 2, 'sauvegarde', '1.0.0', 'hub', 'ssh:198.51.100.2', 'ok', 1),
			('h-0000000000000003', 1, 1, 'sauvegarde', '1.0.0', 'hub', 'ssh:203.0.113.99', 'ok', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func configEssai(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/sw-etage2-running.txt")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestDepotChiffreEtRattache : le dépôt d'une exécution sur console1 va à
// sw-etage2, avec sa série et le site de l'époque ; gardé chiffré.
func TestDepotChiffreEtRattache(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	if err := Deposer(ctx, d, 1, "h-0000000000000001", "running.txt", agentproto.TypeDepotRunning, bytes.NewReader(configEssai(t))); err != nil {
		t.Fatal(err)
	}
	var eq, site int64
	var serie, chemin, origine, hote string
	var aClasser int
	if err := d.DB.QueryRow(`SELECT equipement_id, serie, site_id, chemin, origine, a_classer, nom_hote FROM configs`).
		Scan(&eq, &serie, &site, &chemin, &origine, &aClasser, &hote); err != nil {
		t.Fatal(err)
	}
	if eq != 10 || serie != "FOC1" || site != 1 || origine != "script" || aClasser != 0 || hote != "sw-etage2" {
		t.Fatalf("rattachée à %d %s site %d %s à classer %d hôte %q", eq, serie, site, origine, aClasser, hote)
	}
	brut, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil || len(brut) == 0 || bytes.Contains(brut, []byte("hostname")) || bytes.Contains(brut, []byte("Bgp-Clair")) {
		t.Fatalf("configuration absente ou en clair (%v)", err)
	}
	// SSH : l'adresse de gestion désigne l'équipement du site.
	if err := Deposer(ctx, d, 2, "h-0000000000000002", "running.txt", agentproto.TypeDepotRunning, strings.NewReader("hostname autre-nom\n")); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE equipement_id = 11 AND site_id = 2`); n != 1 {
		t.Fatal("dépôt SSH non rattaché à sw-est")
	}
	// Exécution d'un autre boîtier : refusée.
	if err := Deposer(ctx, d, 2, "h-0000000000000001", "x.txt", agentproto.TypeDepotRunning, strings.NewReader("hostname x\n")); err == nil {
		t.Fatal("exécution d'un autre boîtier acceptée")
	}
	if err := Deposer(ctx, d, 1, "h-0000000000000001", "x.txt", "brouillon", strings.NewReader("x")); err == nil {
		t.Fatal("type inconnu accepté")
	}
}

// TestIdentiqueSansNouvelleVersion : même SHA-256 que la précédente du
// même équipement et du même type : pas de version, revue_le avancé.
func TestIdentiqueSansNouvelleVersion(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	c := configEssai(t)
	if err := Deposer(ctx, d, 1, "h-0000000000000001", "running.txt", agentproto.TypeDepotRunning, bytes.NewReader(c)); err != nil {
		t.Fatal(err)
	}
	d.DB.Exec(`UPDATE configs SET recue_le = 100, revue_le = 100`)
	if err := Deposer(ctx, d, 1, "h-0000000000000001", "running-2.txt", agentproto.TypeDepotRunning, bytes.NewReader(c)); err != nil {
		t.Fatal(err)
	}
	var n, revue int
	d.DB.QueryRow(`SELECT COUNT(*), MAX(revue_le) FROM configs`).Scan(&n, &revue)
	if n != 1 || revue <= 100 {
		t.Fatalf("%d version(s), revue le %d", n, revue)
	}
	// Autre type (startup) : sa propre version.
	if err := Deposer(ctx, d, 1, "h-0000000000000001", "startup.txt", agentproto.TypeDepotStartup, bytes.NewReader(c)); err != nil {
		t.Fatal(err)
	}
	// Contenu changé : nouvelle version.
	if err := Deposer(ctx, d, 1, "h-0000000000000001", "running-3.txt", agentproto.TypeDepotRunning, bytes.NewReader(append(c, "!\n"...))); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE equipement_id = 10`); n != 3 {
		t.Fatalf("%d versions, 3 attendues", n)
	}
}

// TestDepotTFTPAClasser : un dépôt TFTP va à l'équipement dont le hostname
// figure dans le fichier, du site du boîtier ; sinon « à classer ».
func TestDepotTFTPAClasser(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	if err := Deposer(ctx, d, 1, "", "sw-etage2-confg", "", bytes.NewReader(configEssai(t))); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE equipement_id = 10 AND origine = 'tftp' AND type = 'running' AND a_classer = 0`); n != 1 {
		t.Fatal("dépôt TFTP non rattaché par le hostname")
	}
	// Hostname inconnu, ou d'un équipement d'un autre site : à classer.
	for _, c := range []string{"hostname inconnu\n", "hostname sw-est\n", "pas de hostname\n"} {
		if err := Deposer(ctx, d, 1, "", "routeur-confg", "", strings.NewReader(c)); err != nil {
			t.Fatal(err)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE equipement_id IS NULL AND a_classer = 1 AND site_id = 1 AND boitier_id = 1`); n != 3 {
		t.Fatalf("%d à classer, 3 attendues", n)
	}
	// Équipement d'un autre site resté rattaché au boîtier : pas par le
	// hostname.
	d.DB.Exec(`UPDATE equipements SET boitier_id = 1 WHERE id = 11`)
	if err := Deposer(ctx, d, 1, "", "est-confg", "", strings.NewReader("hostname sw-est\n")); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE equipement_id = 11`); n != 0 {
		t.Fatal("rattachée par le hostname à l'équipement d'un autre site")
	}
	d.DB.Exec(`UPDATE equipements SET boitier_id = 2 WHERE id = 11`)
	// Exécution sans équipement connu (adresse inconnue) : le hostname,
	// sinon à classer.
	if err := Deposer(ctx, d, 1, "h-0000000000000003", "r.txt", agentproto.TypeDepotRunning, strings.NewReader("hostname sw-accueil\n")); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE equipement_id = 12 AND origine = 'script'`); n != 1 {
		t.Fatal("dépôt de script non rattaché par le hostname")
	}
}

// TestTypeDuNom : le type d'un dépôt TFTP se lit dans son nom.
func TestTypeDuNom(t *testing.T) {
	for nom, typ := range map[string]string{
		"sw-etage2-confg": "running", "startup-config": "startup", "sw1-running-config.txt": "running",
		"vlan.dat": "autre", "sw1.cfg": "running",
	} {
		if got := typeDuNom(nom); got != typ {
			t.Errorf("typeDuNom(%q) = %q, %q attendu", nom, got, typ)
		}
	}
}
