package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	// Restart with the same key: accepted, witness unchanged.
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

// TestDemarrageConvertitLesConfigurations: at startup on a 0.6.1
// database, the configurations become site files, before the service;
// a second startup does not create any more.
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
	// Session left open by a crashed hub.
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

// baseJ1 creates in dossier a database with the schema of the first
// milestone (migrations 001 to 070), with a user, an open session and a
// box in the tunnel.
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
	// A fresh session is also in enrollment as long as nothing says otherwise.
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
	// Columns and tables of milestone 2 present.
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
	// Unique identifier, case-insensitive; several NULLs allowed.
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

// TestResetDeuxFAHubEnMarche: reset-2fa runs alongside the running hub
// without touching its ongoing terminal sessions.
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
	// The rest of the site still requires a session.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/agent/v1x", nil))
	if w.Code != http.StatusSeeOther {
		t.Errorf("/agent/v1x : code %d", w.Code)
	}
}

// cfgSauvegarde returns a test hub configuration, database created.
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

// TestCommandeBackup: backup creates an archive and prints its name,
// backups lists it; the archive is restored by restore onto an empty
// folder, then onto data in place with --force only.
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
	// A bare name designates an archive of the backup folder.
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

// TestCommandeRestoreScellee: --password-file opens a sealed archive.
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

// interrompreRestauration backs up cfg's hub and leaves its data folder as
// a restore killed after setting the data aside does: marker in place,
// database moved away. Returns the archive's name.
func interrompreRestauration(t *testing.T, cfg app.Config) string {
	t.Helper()
	var sortie bytes.Buffer
	if code := sauvegarderCLI(context.Background(), cfg, &sortie); code != 0 {
		t.Fatalf("backup : code %d, %s", code, sortie.String())
	}
	nom := strings.TrimSpace(sortie.String())
	avant := filepath.Join(cfg.Donnees, "avant-restauration-2026.12.11_10.00.00")
	if err := os.Mkdir(avant, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cfg.Donnees, "relais.db"), filepath.Join(avant, "relais.db")); err != nil {
		t.Fatal(err)
	}
	marqueur := "archive " + filepath.Join(cfg.Sauvegardes, nom) + "\nprevious " + avant + "\n"
	if err := os.WriteFile(filepath.Join(cfg.Donnees, sauvegardes.RestoreMarker), []byte(marqueur), 0o600); err != nil {
		t.Fatal(err)
	}
	return nom
}

// TestDemarrageRestaurationInterrompue: after an interrupted restore, the
// hub and the commands that open the database refuse, without creating a
// database, until restore --force has finished.
func TestDemarrageRestaurationInterrompue(t *testing.T) {
	ctx := context.Background()
	cfg := cfgSauvegarde(t)
	nom := interrompreRestauration(t, cfg)

	_, err := demarrer(ctx, cfg)
	if !errors.Is(err, sauvegardes.ErrRestoreInterrupted) {
		t.Fatalf("demarrer : %v, ErrRestoreInterrupted attendue", err)
	}
	for _, s := range []string{"--force", nom, "avant-restauration-2026.12.11_10.00.00"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("refus %q sans %q", err, s)
		}
	}
	var sortie bytes.Buffer
	if code := sauvegarderCLI(ctx, cfg, &sortie); code != 1 || !strings.Contains(sortie.String(), "--force") {
		t.Fatalf("backup : code %d, %s", code, sortie.String())
	}
	if _, err := os.Stat(filepath.Join(cfg.Donnees, "relais.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("base créée malgré le marqueur : %v", err)
	}

	sortie.Reset()
	if code := restaurerCLI(ctx, cfg, []string{nom, "--force"}, &sortie); code != 0 {
		t.Fatalf("restore --force : code %d, %s", code, sortie.String())
	}
	if _, err := os.Stat(filepath.Join(cfg.Donnees, sauvegardes.RestoreMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marqueur laissé : %v", err)
	}
	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.DB.Close()
}

// TestServeRestaurationInterrompue: the binary itself (serve) refuses to
// start, with the message, and exits in error.
func TestServeRestaurationInterrompue(t *testing.T) {
	if os.Getenv("RELAIS_TEST_SERVE") == "1" {
		os.Args = []string{"relais-hub", "serve"}
		main()
		return
	}
	cfg := cfgSauvegarde(t)
	interrompreRestauration(t, cfg)
	ctx, annuler := context.WithTimeout(context.Background(), time.Minute)
	defer annuler()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServeRestaurationInterrompue$")
	cmd.Env = append(os.Environ(), "RELAIS_TEST_SERVE=1",
		"RELAIS_MASTER_KEY="+base64.StdEncoding.EncodeToString(cleA),
		"RELAIS_DATA_DIR="+cfg.Donnees, "RELAIS_BACKUP_DIR="+cfg.Sauvegardes,
		"RELAIS_LISTEN=127.0.0.1:0", "RELAIS_AGENT_LISTEN=127.0.0.1:0", "RELAIS_SSH_LISTEN=off")
	sortie, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != nil {
		t.Fatalf("serve a démarré (%v) : %s", err, sortie)
	}
	if !strings.Contains(string(sortie), "restore interrupted") || !strings.Contains(string(sortie), "--force") {
		t.Fatalf("serve : %s", sortie)
	}
	t.Logf("serve : %s", sortie)
	if _, err := os.Stat(filepath.Join(cfg.Donnees, "relais.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("base créée malgré le marqueur : %v", err)
	}
}

// TestCommandeRestoreHubEnMarche: the hub holds the data folder, the
// restore is refused without touching anything.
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

// TestServeursHTTP: both ports close idle keep-alive connections; no
// ReadTimeout or WriteTimeout, which would cut the WebSockets (terminal,
// web screen, agents) and the large uploads and downloads.
func TestServeursHTTP(t *testing.T) {
	l := serveursHTTP(app.Config{Ecoute: ":8080", EcouteAgents: ":8443"}, http.NotFoundHandler(), http.NotFoundHandler())
	if len(l) != 2 || l[0].Addr != ":8080" || l[1].Addr != ":8443" {
		t.Fatalf("serveurs : %+v", l)
	}
	for _, s := range l {
		if s.ReadHeaderTimeout != 10*time.Second || s.IdleTimeout != 2*time.Minute {
			t.Errorf("%s : ReadHeaderTimeout %v, IdleTimeout %v", s.Addr, s.ReadHeaderTimeout, s.IdleTimeout)
		}
		if s.ReadTimeout != 0 || s.WriteTimeout != 0 {
			t.Errorf("%s : ReadTimeout %v, WriteTimeout %v", s.Addr, s.ReadTimeout, s.WriteTimeout)
		}
	}
}

// TestAvertissementProxy: an https public address without trusted
// proxies gets one warning line at startup; anything else, none.
func TestAvertissementProxy(t *testing.T) {
	cle := base64.StdEncoding.EncodeToString(make([]byte, chiffrement.TailleCle))
	cas := []struct {
		env  map[string]string
		veut bool
	}{
		{map[string]string{"RELAIS_PUBLIC_URL": "https://relais.example.test"}, true},
		{map[string]string{"RELAIS_PUBLIC_URL": "https://relais.example.test", "RELAIS_TRUSTED_PROXIES": "172.18.0.0/16"}, false},
		{map[string]string{"RELAIS_PUBLIC_URL": "http://192.0.2.10:8470"}, false},
		{map[string]string{}, false},
	}
	for _, c := range cas {
		c.env["RELAIS_MASTER_KEY"] = cle
		cfg, err := app.ChargerConfig(func(k string) string { return c.env[k] })
		if err != nil {
			t.Fatal(err)
		}
		var sortie bytes.Buffer
		avertirProxy(cfg, &sortie)
		if got := sortie.String(); c.veut != (got != "") || strings.Count(got, "\n") > 1 {
			t.Errorf("%v : %q", c.env, got)
		}
		if c.veut && !strings.Contains(sortie.String(), "RELAIS_TRUSTED_PROXIES") {
			t.Errorf("warning without the variable: %q", sortie.String())
		}
	}
}

// TestRotateKey: rotate-key reads the new key from a file or a variable,
// never from its arguments, refuses while the hub runs, and the hub then
// starts with the new key only; the key never reaches the output.
func TestRotateKey(t *testing.T) {
	ctx := context.Background()
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}
	d, err := demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.DB.Close()
	b64 := base64.StdEncoding.EncodeToString(cleB)
	fichier := filepath.Join(t.TempDir(), "nouvelle.key")
	if err := os.WriteFile(fichier, []byte(b64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var sortie bytes.Buffer
	env := func(k string) string { return map[string]string{"RELAIS_NEW_MASTER_KEY_FILE": fichier}[k] }
	if code := rotateKeyCLI(ctx, cfg, []string{b64}, env, &sortie); code != 2 {
		t.Fatalf("clé en argument : code %d", code)
	}
	if code := rotateKeyCLI(ctx, cfg, nil, func(string) string { return "" }, &sortie); code != 2 {
		t.Fatalf("sans nouvelle clé : code %d", code)
	}
	liberer, err := sauvegardes.VerrouillerHub(cfg.Donnees)
	if err != nil {
		t.Fatal(err)
	}
	if code := rotateKeyCLI(ctx, cfg, nil, env, &sortie); code != 1 {
		t.Fatalf("hub en marche : code %d", code)
	}
	liberer()
	sortie.Reset()
	if code := rotateKeyCLI(ctx, cfg, nil, env, &sortie); code != 0 {
		t.Fatalf("code %d : %s", code, sortie.String())
	}
	if strings.Contains(sortie.String(), b64) || strings.Contains(sortie.String(), base64.StdEncoding.EncodeToString(cleA)) {
		t.Fatal("clé dans la sortie")
	}
	if !strings.Contains(sortie.String(), "avant-rotation-") {
		t.Errorf("sortie sans l'état précédent : %q", sortie.String())
	}
	if _, err := demarrer(ctx, cfg); !errors.Is(err, chiffrement.ErrMauvaiseCle) {
		t.Fatalf("ancienne clé : %v", err)
	}
	cfg.Cle = cleB
	d, err = demarrer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.DB.Close()
}

// TestDemarrageApresRotationInterrompue: the hub refuses a data folder
// whose rotation did not finish.
func TestDemarrageApresRotationInterrompue(t *testing.T) {
	cfg := app.Config{Donnees: t.TempDir(), Cle: cleA}
	if err := os.WriteFile(filepath.Join(cfg.Donnees, sauvegardes.RotationMarker), []byte("phase install\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := demarrer(context.Background(), cfg); !errors.Is(err, sauvegardes.ErrRotationInterrupted) {
		t.Fatalf("démarrage : %v", err)
	}
	if _, err := ouvrirBase(context.Background(), cfg); !errors.Is(err, sauvegardes.ErrRotationInterrupted) {
		t.Fatalf("ligne de commande : %v", err)
	}
}
