package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/sauvegardes"
	"github.com/Ops-Lorva/relais/internal/store/storetest"
	"github.com/Ops-Lorva/relais/internal/web"
)

var (
	cleA = []byte("relais-cle-A-de-test-32-octets-!")
	cleB = []byte("relais-cle-B-de-test-32-octets-!")
)

func temoin(t *testing.T, d *app.Deps) []byte {
	t.Helper()
	var b []byte
	if err := d.DB.QueryRow(`SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDemarrageCleIncorrecte(t *testing.T) {
	ctx := context.Background()
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}

	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	avant := temoin(t, d)
	d.DB.Close()

	// Redémarrage avec la même clé : accepté, témoin inchangé.
	d, err = demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(temoin(t, d), avant) {
		t.Fatal("témoin réécrit avec la même clé")
	}
	d.DB.Close()

	cfg.Cle = cleB
	if _, err := demarrer(ctx, cfg); !errors.Is(err, chiffrement.ErrMauvaiseCle) {
		t.Fatalf("clé B : %v, ErrMauvaiseCle attendue", err)
	}

	cfg.Cle = cleA
	d, err = demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DB.Close()
	if !bytes.Equal(temoin(t, d), avant) {
		t.Fatal("témoin modifié par le démarrage refusé")
	}
}

// TestDemarrageConvertitLesConfigurations : au démarrage sur une base
// 0.6.1, les configurations deviennent des fichiers des sites, avant le
// service ; un second démarrage n'en crée pas d'autres.
func TestDemarrageConvertitLesConfigurations(t *testing.T) {
	ctx := context.Background()
	_, dossier := storetest.Charger(t)
	cfg := app.Config{Donnees: dossier, Cle: storetest.CleBrute(t), TailleMaxEnvoi: 1 << 30}
	for range 2 {
		d, err := demarrer(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var correspondances, fichiers int
		d.DB.QueryRow(`SELECT COUNT(*) FROM configs_fichiers`).Scan(&correspondances)
		d.DB.QueryRow(`SELECT COUNT(*) FROM fichiers WHERE nom LIKE '%.cfg'`).Scan(&fichiers)
		d.DB.Close()
		if correspondances != 6 || fichiers != 6 {
			t.Fatalf("%d correspondances, %d fichiers ; 6 attendus", correspondances, fichiers)
		}
	}
}

func TestDemarrageMarqueSessionsInterrompues(t *testing.T) {
	ctx := context.Background()
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}
	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Session laissée ouverte par un hub planté.
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom) VALUES (1, 'Relais-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO sessions_terminal (id, boitier_id, port_id, debut) VALUES (1, 1, 'console1', 1764700000)`); err != nil {
		t.Fatal(err)
	}
	d.DB.Close()

	d, err = demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DB.Close()
	var fin, interrompue int64
	if err := d.DB.QueryRow(`SELECT IFNULL(fin, 0), interrompue FROM sessions_terminal WHERE id = 1`).Scan(&fin, &interrompue); err != nil {
		t.Fatal(err)
	}
	if fin == 0 || interrompue != 1 {
		t.Fatalf("fin=%d interrompue=%d", fin, interrompue)
	}
}

// baseJ1 crée dans dossier une base au schéma du premier jalon (migrations
// 001 à 070), avec un utilisateur, une session ouverte et un boîtier dans
// le tunnel.
func baseJ1(t *testing.T, dossier string) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(dossier, "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, appliquee_le INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"001_schema.sql", "040_droits_sites.sql", "070_sessions_interrompues.sql"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "internal", "store", "migrations", v))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(b)); err != nil {
			t.Fatalf("%s : %v", v, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations VALUES (?, 1)`, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'lea@example.test', 'Léa', 'admin', 'x', 1)`,
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le) VALUES ('h', 1, 1, 4102444800)`,
		`INSERT INTO boitiers (id, nom, ip_tunnel, cree_le) VALUES (1, 'Relais-01', '10.77.0.2', 1764700000)`,
		`INSERT INTO boitiers (id, nom) VALUES (2, 'Relais-02')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrationBaseJ1(t *testing.T) {
	ctx := context.Background()
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}
	baseJ1(t, cfg.Donnees)
	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DB.Close()
	var etat string
	if err := d.DB.QueryRow(`SELECT etat FROM sessions_web WHERE jeton_hash = 'h'`).Scan(&etat); err != nil || etat != "inscription" {
		t.Fatalf("session J1 : etat %q, %v", etat, err)
	}
	var etape string
	if err := d.DB.QueryRow(`SELECT valeur FROM meta WHERE cle = 'installation_etape'`).Scan(&etape); err != nil || etape != "fini" {
		t.Fatalf("installation_etape %q, %v", etape, err)
	}
	var ip string
	var du int64
	if err := d.DB.QueryRow(`SELECT ip, du FROM boitier_ips WHERE boitier_id = 1 AND au IS NULL`).Scan(&ip, &du); err != nil || ip != "10.77.0.2" || du != 1764700000 {
		t.Fatalf("boitier_ips : %q %d %v", ip, du, err)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM boitier_ips`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d ligne(s) dans boitier_ips", n)
	}
	var nom, depot, ref string
	if err := d.DB.QueryRow(`SELECT nom, depot, ref FROM sources WHERE officielle = 1 AND active = 1 AND type = 'github'`).Scan(&nom, &depot, &ref); err != nil ||
		depot != "Ops-Lorva/relais-library" || ref != "main" {
		t.Fatalf("source officielle : %q %q %q %v", nom, depot, ref, err)
	}
	// Une session neuve est aussi en inscription tant que rien ne dit le contraire.
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, expire_le) VALUES ('h2', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE sessions_web SET etat = 'autre' WHERE jeton_hash = 'h2'`); err == nil {
		t.Fatal("etat hors liste accepté")
	}
}

func TestMigrationJ2BaseNeuve(t *testing.T) {
	ctx := context.Background()
	d, err := demarrer(ctx, app.Config{Donnees: t.TempDir(), Cle: cleA})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DB.Close()
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM meta WHERE cle = 'installation_etape'`).Scan(&n)
	if n != 0 {
		t.Fatal("hub neuf marqué installé")
	}
	// Colonnes et tables du jalon 2 présentes.
	for _, q := range []string{
		`SELECT pin_empreinte, pin_le, identifiant FROM utilisateurs`,
		`SELECT id, utilisateur_id, nom, secret, dernier_pas, cree_le, confirme_le, retire_le FROM totp`,
		`SELECT id, utilisateur_id, nom, credential_id, cle_publique, aaguid, compteur, transports, drapeaux, cree_le, utilisee_le, retiree_le FROM passkeys`,
		`SELECT id, utilisateur_id, code_hash, cree_le, utilise_le, remplace_le FROM codes_secours`,
		`SELECT id, utilisateur_id, session_hash, usage, donnees, cree_le, expire_le, utilise_le FROM defis_webauthn`,
		`SELECT etat, facteur FROM sessions_web`,
		`SELECT jeton_hash, session_hash, cree_le, expire_le FROM elevations`,
		`SELECT jeton_hash, utilisateur_id, cree_par, cree_le, expire_le, utilise_le, annulee_le FROM invitations`,
		`SELECT id, nom, type, url, secret, evenements, langue, actif, cree_par, cree_le, desactive_le FROM webhooks`,
		`SELECT utilisateur_id, evenement, actif, maj_le FROM abonnements`,
		`SELECT id, canal, cible, evenement, charge, cree_le, essais, prochain_le, envoye_le, abandonne_le, derniere_erreur FROM envois`,
		`SELECT ip_tunnel_cible, tunnel_version, techniciens_version, techniciens_empreinte FROM boitiers`,
		`SELECT boitier_id, ip, reseau, du, au FROM boitier_ips`,
		`SELECT id, boitier_id, fichier_id, demande_par, demande_le, jusqua, telecharge_le, pret_le, erreur, annule_le FROM transferts`,
		`SELECT dossier, origine, source_element_id, retire_le FROM scripts`,
		`SELECT source_element_id FROM fichiers`,
		`SELECT id, nom, type, depot, ref, url, entete_nom, secret, officielle, active, intervalle, revision, synchro_le, erreur, cree_par, cree_le, desactivee_le FROM sources`,
		`SELECT id, source_id, type, chemin, nom, version, manifeste, taille, sha512, md5, donnees, revision, vu_le, disparu_le FROM source_elements`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Errorf("%s : %v", q, err)
		}
	}
	// Identifiant unique sans tenir compte de la casse ; plusieurs NULL permis.
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le, identifiant) VALUES (1, 'a@example.test', 'A', 'admin', 'x', 1, 'JDupont')`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (2, 'b@example.test', 'B', 'admin', 'x', 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (3, 'c@example.test', 'C', 'admin', 'x', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET identifiant = 'jdupont' WHERE id = 2`); err == nil {
		t.Error("identifiant en double accepté")
	}
}

func TestResetDeuxFAInconnu(t *testing.T) {
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}
	var sortie bytes.Buffer
	if code := reinitialiserDeuxFA(context.Background(), cfg, "personne@example.test", &sortie); code != 1 {
		t.Fatalf("code %d, 1 attendu", code)
	}
	if !strings.Contains(sortie.String(), "personne@example.test") {
		t.Errorf("sortie %q", sortie.String())
	}
	if code := reinitialiserDeuxFA(context.Background(), cfg, "", &sortie); code != 2 {
		t.Fatalf("sans e-mail : code %d, 2 attendu", code)
	}
}

// TestResetDeuxFAHubEnMarche : reset-2fa se lance à côté du hub qui
// tourne sans toucher à ses sessions de terminal en cours.
func TestResetDeuxFAHubEnMarche(t *testing.T) {
	ctx := context.Background()
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}
	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DB.Close()
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'lea@example.test', 'Léa', 'admin', 'x', 1)`,
		`INSERT INTO boitiers (id, nom) VALUES (1, 'Relais-01')`,
		`INSERT INTO sessions_terminal (id, boitier_id, port_id, debut) VALUES (1, 1, 'console1', 1764700000)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var sortie bytes.Buffer
	if code := reinitialiserDeuxFA(ctx, cfg, "lea@example.test", &sortie); code != 0 {
		t.Fatalf("code %d : %s", code, sortie.String())
	}
	var fin, interrompue int64
	if err := d.DB.QueryRow(`SELECT IFNULL(fin, 0), interrompue FROM sessions_terminal WHERE id = 1`).Scan(&fin, &interrompue); err != nil {
		t.Fatal(err)
	}
	if fin != 0 || interrompue != 0 {
		t.Fatalf("session en cours touchée : fin=%d interrompue=%d", fin, interrompue)
	}
}

func TestCheckLibrary(t *testing.T) {
	var sortie bytes.Buffer
	valide := t.TempDir()
	if err := os.WriteFile(filepath.Join(valide, "relais-library.yaml"), []byte("format: 1\nnom: Test\ndescription: Catalogue vide.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := verifierBibliotheque(valide, &sortie); code != 0 {
		t.Fatalf("dossier valide : code %d\n%s", code, sortie.String())
	}
	if code := verifierBibliotheque(t.TempDir(), &sortie); code != 1 {
		t.Fatalf("dossier sans relais-library.yaml : code %d", code)
	}
	if code := verifierBibliotheque("", &sortie); code != 2 {
		t.Fatalf("sans dossier : code %d", code)
	}
	if code := verifierBibliotheque(filepath.Join(t.TempDir(), "absent"), &sortie); code != 1 {
		t.Fatalf("dossier absent : code %d", code)
	}
}

func TestFichiersAgentHorsCookie(t *testing.T) {
	d := apptest.Deps(t)
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('lea@example.test', 'Léa', 'admin', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	h := web.Nouveau(d, passerelle.New(d))
	for _, chemin := range []string{"/agent/v1/files/1", "/agent/v1"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code == http.StatusSeeOther || w.Header().Get("Location") != "" {
			t.Errorf("%s : renvoyé vers %q, le gestionnaire des agents doit répondre", chemin, w.Header().Get("Location"))
		}
	}
	// Le reste du site exige toujours une session.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/agent/v1x", nil))
	if w.Code != http.StatusSeeOther {
		t.Errorf("/agent/v1x : code %d", w.Code)
	}
}

// cfgSauvegarde rend une configuration de hub de test, base créée.
func cfgSauvegarde(t *testing.T) app.Config {
	t.Helper()
	cfg := app.Config{Donnees: t.TempDir(), Sauvegardes: t.TempDir(), Cle: cleA}
	d, err := demarrer(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO sites (nom, cree_le) VALUES ('Clinique Nord', 1)`); err != nil {
		t.Fatal(err)
	}
	d.DB.Close()
	return cfg
}

// TestCommandeBackup : backup crée une archive et imprime son nom,
// backups la liste ; l'archive se restaure par restore sur un dossier
// vide, puis sur des données en place avec --force seulement.
func TestCommandeBackup(t *testing.T) {
	ctx := context.Background()
	cfg := cfgSauvegarde(t)
	var sortie bytes.Buffer
	if code := sauvegarderCLI(ctx, cfg, &sortie); code != 0 {
		t.Fatalf("backup : code %d, %s", code, sortie.String())
	}
	nom := strings.TrimSpace(sortie.String())
	if _, err := os.Stat(filepath.Join(cfg.Sauvegardes, nom)); err != nil {
		t.Fatalf("archive %q : %v", nom, err)
	}
	sortie.Reset()
	if code := listerSauvegardes(cfg, &sortie); code != 0 || !strings.Contains(sortie.String(), nom) {
		t.Fatalf("backups : code %d, %s", code, sortie.String())
	}

	neuf := cfg
	neuf.Donnees = filepath.Join(t.TempDir(), "neuf")
	sortie.Reset()
	// Un nom seul désigne une archive du dossier de sauvegarde.
	if code := restaurerCLI(ctx, neuf, []string{nom}, &sortie); code != 0 {
		t.Fatalf("restore : code %d, %s", code, sortie.String())
	}
	d, err := demarrer(ctx, neuf)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM sites WHERE nom = 'Clinique Nord'`).Scan(&n)
	d.DB.Close()
	if n != 1 {
		t.Fatalf("site restauré : %d", n)
	}

	sortie.Reset()
	if code := restaurerCLI(ctx, neuf, []string{nom}, &sortie); code != 1 || !strings.Contains(sortie.String(), "--force") {
		t.Fatalf("restore sans --force sur des données : code %d, %s", code, sortie.String())
	}
	sortie.Reset()
	if code := restaurerCLI(ctx, neuf, []string{filepath.Join(cfg.Sauvegardes, nom), "--force"}, &sortie); code != 0 || !strings.Contains(sortie.String(), "avant-restauration-") {
		t.Fatalf("restore --force : code %d, %s", code, sortie.String())
	}
	if code := restaurerCLI(ctx, neuf, nil, &sortie); code != 2 {
		t.Fatalf("restore sans archive : code %d", code)
	}
	if code := restaurerCLI(ctx, neuf, []string{nom, "--inconnue"}, &sortie); code != 2 {
		t.Fatalf("restore option inconnue : code %d", code)
	}
}

// TestCommandeRestoreScellee : --password-file ouvre une archive scellée.
func TestCommandeRestoreScellee(t *testing.T) {
	ctx := context.Background()
	cfg := cfgSauvegarde(t)
	var sortie bytes.Buffer
	if code := sauvegarderCLI(ctx, cfg, &sortie); code != 0 {
		t.Fatalf("backup : code %d, %s", code, sortie.String())
	}
	scellee := filepath.Join(t.TempDir(), "scellee.zip")
	f, _ := os.Create(scellee)
	if err := sauvegardes.Sceller(filepath.Join(cfg.Sauvegardes, strings.TrimSpace(sortie.String())), f, "mot de passe d'essai"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	fichierMdp := filepath.Join(t.TempDir(), "mdp")
	os.WriteFile(fichierMdp, []byte("mot de passe d'essai\n"), 0o600)
	neuf := cfg
	neuf.Donnees = filepath.Join(t.TempDir(), "neuf")
	sortie.Reset()
	if code := restaurerCLI(ctx, neuf, []string{scellee}, &sortie); code != 1 {
		t.Fatalf("restore scellée sans mot de passe : code %d, %s", code, sortie.String())
	}
	sortie.Reset()
	if code := restaurerCLI(ctx, neuf, []string{scellee, "--password-file", fichierMdp}, &sortie); code != 0 {
		t.Fatalf("restore scellée : code %d, %s", code, sortie.String())
	}
}

// TestCommandeRestoreHubEnMarche : le hub tient le dossier de données,
// la restauration est refusée sans rien toucher.
func TestCommandeRestoreHubEnMarche(t *testing.T) {
	ctx := context.Background()
	cfg := cfgSauvegarde(t)
	var sortie bytes.Buffer
	if code := sauvegarderCLI(ctx, cfg, &sortie); code != 0 {
		t.Fatalf("backup : code %d, %s", code, sortie.String())
	}
	nom := strings.TrimSpace(sortie.String())
	liberer, err := sauvegardes.VerrouillerHub(cfg.Donnees)
	if err != nil {
		t.Fatal(err)
	}
	defer liberer()
	sortie.Reset()
	if code := restaurerCLI(ctx, cfg, []string{nom, "--force"}, &sortie); code != 1 || !strings.Contains(sortie.String(), "arrêter") {
		t.Fatalf("restore hub en marche : code %d, %s", code, sortie.String())
	}
	if l, _ := filepath.Glob(filepath.Join(cfg.Donnees, "avant-restauration-*")); len(l) != 0 {
		t.Fatalf("état déplacé : %v", l)
	}
}
