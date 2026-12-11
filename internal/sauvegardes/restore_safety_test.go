package sauvegardes

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

// crashAt makes the restore stop with an error right after step, as if
// the process had been killed there; restored at the end of the test.
func crashAt(t *testing.T, step string, check func()) {
	t.Helper()
	t.Cleanup(func() { afterStep = func(string) error { return nil } })
	afterStep = func(s string) error {
		if check != nil {
			check()
		}
		if s == step {
			return errors.New("simulated crash after " + s)
		}
		return nil
	}
}

// TestRestoreMarkerInterrupted: the marker is written before anything is
// set aside, stays when the restore dies halfway, makes CheckRestore
// refuse while naming the folder of the previous data, and is cleared by
// a rerun with --force.
func TestRestoreMarkerInterrupted(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	donnees := d.Cfg.Donnees
	marker := filepath.Join(donnees, RestoreMarker)
	if err := CheckRestore(donnees); err != nil {
		t.Fatalf("no restore yet: %v", err)
	}

	checked := false
	crashAt(t, stepSetAside, func() {
		if checked {
			return
		}
		checked = true
		// First step: the marker is durable and nothing has moved yet.
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("no marker at the first step: %v", err)
		}
		if _, err := os.Stat(filepath.Join(donnees, "relais.db")); err != nil {
			t.Errorf("database moved before the marker: %v", err)
		}
	})
	if _, err := Restaurer(context.Background(), d.Cfg, archive, "", true, instantRestauration); err == nil {
		t.Fatal("simulated crash not reported")
	}
	if !checked {
		t.Fatal("step hook never called")
	}
	if _, err := os.Stat(filepath.Join(donnees, "relais.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("crash after setting aside: database still in place (%v)", err)
	}
	avant := filepath.Join(donnees, prefixeAvant+instantRestauration.Format(formatDate))
	if _, err := os.Stat(filepath.Join(avant, "relais.db")); err != nil {
		t.Fatalf("previous data not kept: %v", err)
	}

	err := CheckRestore(donnees)
	if !errors.Is(err, ErrRestoreInterrupted) {
		t.Fatalf("CheckRestore: %v, ErrRestoreInterrupted expected", err)
	}
	for _, s := range []string{"--force", filepath.Base(avant), filepath.Base(archive)} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("refusal %q does not mention %q", err, s)
		}
	}
	// The marker never goes into an archive.
	if !exclu(RestoreMarker, true) {
		t.Error("marker not excluded from backups")
	}

	// Rerun: the marker names both folders of previous data, then is
	// cleared on success.
	crashAt(t, stepInstalled, nil)
	plusTard := instantRestauration.Add(time.Minute)
	if _, err := Restaurer(context.Background(), d.Cfg, archive, "", true, plusTard); err == nil {
		t.Fatal("simulated crash not reported")
	}
	err = CheckRestore(donnees)
	if !errors.Is(err, ErrRestoreInterrupted) || !strings.Contains(err.Error(), filepath.Base(avant)) {
		t.Fatalf("second interruption: %v, first folder of previous data expected", err)
	}

	afterStep = func(string) error { return nil }
	if _, err := Restaurer(context.Background(), d.Cfg, archive, "", true, plusTard.Add(time.Minute)); err != nil {
		t.Fatalf("rerun with --force: %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker left after success: %v", err)
	}
	if err := CheckRestore(donnees); err != nil {
		t.Fatalf("CheckRestore after success: %v", err)
	}
	if _, err := os.Stat(filepath.Join(avant, "relais.db")); err != nil {
		t.Fatalf("first previous data removed: %v", err)
	}
}

// TestRestoreRemovesStaleExtractions: a successful restore removes the
// extraction folders of killed restores, and those only: neither the
// states set aside nor what a symbolic link points to.
func TestRestoreRemovesStaleExtractions(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	donnees := d.Cfg.Donnees
	stale := filepath.Join(donnees, ".restauration-2026.12.01_09.00.00")
	if err := os.MkdirAll(filepath.Join(stale, "data", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(stale, "relais.db"), []byte("partial"), 0o600)
	os.WriteFile(filepath.Join(stale, "data", "sessions", "1.cast.rlv"), []byte("partial"), 0o600)
	dehors := t.TempDir()
	os.WriteFile(filepath.Join(dehors, "keep"), []byte("outside"), 0o600)
	if err := os.Symlink(dehors, filepath.Join(donnees, ".restauration-link")); err != nil {
		t.Fatal(err)
	}

	r, err := Restaurer(context.Background(), d.Cfg, archive, "", true, instantRestauration)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale extraction left: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dehors, "keep")); err != nil {
		t.Fatalf("file outside the data folder removed: %v", err)
	}
	for _, p := range []string{
		filepath.Join(donnees, "avant-restauration-2026.12.01_10.00.00", "relais.db"),
		filepath.Join(r.AncienEtat, "relais.db"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("state set aside removed: %v", err)
		}
	}
}

// TestRestoreRemovesNoExtractionOnFailure: a refused restore leaves the
// stale extractions alone.
func TestRestoreRemovesNoExtractionOnFailure(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	stale := filepath.Join(d.Cfg.Donnees, ".restauration-2026.12.01_09.00.00")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Restaurer(context.Background(), d.Cfg, archive, "", false, instantRestauration); !errors.Is(err, ErrDonneesPresentes) {
		t.Fatalf("%v, ErrDonneesPresentes expected", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("stale extraction removed by a refused restore: %v", err)
	}
}

// ouvrir opens a restored database.
func ouvrir(t *testing.T, donnees string) *sql.DB {
	t.Helper()
	db, err := store.Ouvrir(context.Background(), filepath.Join(donnees, "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// compter checks the number of rows of each query.
func compter(t *testing.T, db *sql.DB, attendus map[string]int) {
	t.Helper()
	for q, n := range attendus {
		var got int
		if err := db.QueryRow(q).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if got != n {
			t.Errorf("%s: %d, expected %d", q, got, n)
		}
	}
}

// ajouterSessions adds to a populated hub web sessions, an elevation, a
// WebAuthn challenge, and the credentials a restore must keep.
func ajouterSessions(t *testing.T, db *sql.DB) {
	t.Helper()
	loin := time.Now().Add(24 * time.Hour).Unix()
	for _, q := range []string{
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat) VALUES ('s-ok', 1, 1, ` + strconv.FormatInt(loin, 10) + `, 'ok')`,
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat) VALUES ('s-2fa', 1, 1, ` + strconv.FormatInt(loin, 10) + `, 'deuxfa')`,
		`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES ('e1', 's-ok', 1, ` + strconv.FormatInt(loin, 10) + `)`,
		`INSERT INTO defis_webauthn (id, utilisateur_id, session_hash, usage, donnees, cree_le, expire_le) VALUES ('d1', 1, 's-2fa', 'connexion', '{}', 1, ` + strconv.FormatInt(loin, 10) + `)`,
		`INSERT INTO passkeys (utilisateur_id, nom, credential_id, cle_publique, cree_le) VALUES (1, 'clé', x'01', x'02', 1)`,
		`INSERT INTO totp (utilisateur_id, nom, secret, cree_le, confirme_le) VALUES (1, 'app', x'03', 1, 1)`,
		`INSERT INTO invitations (jeton_hash, utilisateur_id, cree_le, expire_le) VALUES ('i1', 1, 1, ` + strconv.FormatInt(loin, 10) + `)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// TestRestorePurgesSessions: a restore closes the web sessions, their
// elevations and the pending WebAuthn challenges, from a plain or a
// sealed archive; API keys, invitations, users and their factors stay.
func TestRestorePurgesSessions(t *testing.T) {
	for _, scellee := range []bool{false, true} {
		d := nouveauHub(t)
		peupler(t, d)
		ajouterSessions(t, d.DB)
		if _, err := d.DB.Exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (1, 'mcp', 'k1', 1)`); err != nil {
			t.Fatal(err)
		}
		a, err := Creer(context.Background(), d, Systeme)
		if err != nil {
			t.Fatal(err)
		}
		d.DB.Close()
		archive, mdp := filepath.Join(d.Cfg.Sauvegardes, a.Nom), ""
		if scellee {
			archive, mdp = sceller(t, archive, motDePasseTest), motDePasseTest
		}
		if _, err := Restaurer(context.Background(), d.Cfg, archive, mdp, true, instantRestauration); err != nil {
			t.Fatalf("sealed %v: %v", scellee, err)
		}
		compter(t, ouvrir(t, d.Cfg.Donnees), map[string]int{
			`SELECT COUNT(*) FROM sessions_web`:                                               0,
			`SELECT COUNT(*) FROM elevations`:                                                 0,
			`SELECT COUNT(*) FROM defis_webauthn`:                                             0,
			`SELECT COUNT(*) FROM cles_api WHERE hash = 'k1' AND revoque_le IS NULL`:          1,
			`SELECT COUNT(*) FROM invitations WHERE jeton_hash = 'i1'`:                        1,
			`SELECT COUNT(*) FROM utilisateurs WHERE id = 1 AND mdp_hash = 'x' AND actif = 1`: 1,
			`SELECT COUNT(*) FROM passkeys WHERE utilisateur_id = 1`:                          1,
			`SELECT COUNT(*) FROM totp WHERE utilisateur_id = 1 AND confirme_le = 1`:          1,
			`SELECT COUNT(*) FROM journal WHERE action = 'journal.backup_restored'`:           1,
		})
	}
}

// TestRestoreOldSchemaPurgesSessions: an archive of an older schema (the
// 2FA one) is restored, migrated, and its sessions closed.
func TestRestoreOldSchemaPurgesSessions(t *testing.T) {
	ctx := context.Background()
	donnees := t.TempDir()
	chemin := filepath.Join(donnees, "relais.db")
	storetest.Construire(t, chemin, "100_jalon2.sql")
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { brute.Close() })
	if _, err := brute.Exec(`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'lea@example.test', 'Léa', 'admin', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	ajouterSessions(t, brute)
	cles, err := chiffrement.NouveauTrousseau(apptest.CleTest)
	if err != nil {
		t.Fatal(err)
	}
	d := &app.Deps{DB: brute, Cles: cles, Evenements: evenements.NouveauBus(),
		Cfg: app.Config{Donnees: donnees, Sauvegardes: t.TempDir(), SourceCle: "env", Cle: apptest.CleTest}}
	a, err := Creer(ctx, d, Systeme)
	if err != nil {
		t.Fatal(err)
	}
	brute.Close()

	cfg := d.Cfg
	cfg.Donnees = filepath.Join(t.TempDir(), "neuf")
	if _, err := Restaurer(ctx, cfg, filepath.Join(d.Cfg.Sauvegardes, a.Nom), "", false, instantRestauration); err != nil {
		t.Fatal(err)
	}
	connues, err := migrationsConnues(ctx)
	if err != nil {
		t.Fatal(err)
	}
	compter(t, ouvrir(t, cfg.Donnees), map[string]int{
		`SELECT COUNT(*) FROM schema_migrations`:                                len(connues),
		`SELECT COUNT(*) FROM sessions_web`:                                     0,
		`SELECT COUNT(*) FROM elevations`:                                       0,
		`SELECT COUNT(*) FROM defis_webauthn`:                                   0,
		`SELECT COUNT(*) FROM passkeys`:                                         1,
		`SELECT COUNT(*) FROM invitations`:                                      1,
		`SELECT COUNT(*) FROM utilisateurs WHERE mdp_hash = 'x'`:                1,
		`SELECT COUNT(*) FROM journal WHERE action = 'journal.backup_restored'`: 1,
	})
}
