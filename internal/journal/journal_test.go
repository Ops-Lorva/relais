package journal

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/store"
)

func base(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Ouvrir(context.Background(), filepath.Join(t.TempDir(), "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestEcrireJournal(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	if _, err := db.ExecContext(ctx, `INSERT INTO utilisateurs(id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'bruno@example.test', 'Bruno', 'admin', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	acteur := int64(1)
	if err := Ecrire(ctx, db, &acteur, "Bruno", nil, "Crée le site", "Clinique Nord"); err != nil {
		t.Fatal(err)
	}
	if err := Ecrire(ctx, db, nil, "système", nil, "Démarrage", ""); err != nil {
		t.Fatal(err)
	}

	var quand int64
	var acteurID sql.NullInt64
	var nom, action, detail string
	var boitier sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT quand, acteur_id, acteur, boitier_id, action, detail FROM journal ORDER BY id LIMIT 1`).
		Scan(&quand, &acteurID, &nom, &boitier, &action, &detail)
	if err != nil {
		t.Fatal(err)
	}
	if quand == 0 || acteurID.Int64 != 1 || nom != "Bruno" || boitier.Valid || action != "Crée le site" || detail != "Clinique Nord" {
		t.Fatalf("ligne : %d %v %s %v %s %s", quand, acteurID, nom, boitier, action, detail)
	}
	var n int
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal WHERE acteur_id IS NULL`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d lignes sans acteur, 1 attendue", n)
	}
}

func TestJournalNonModifiable(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	if err := Ecrire(ctx, db, nil, "système", nil, "Démarrage", ""); err != nil {
		t.Fatal(err)
	}
	_, err := db.ExecContext(ctx, `UPDATE journal SET action = 'autre'`)
	if err == nil || !strings.Contains(err.Error(), "journal non modifiable") {
		t.Fatalf("UPDATE : %v", err)
	}
	_, err = db.ExecContext(ctx, `DELETE FROM journal`)
	if err == nil || !strings.Contains(err.Error(), "journal non modifiable") {
		t.Fatalf("DELETE : %v", err)
	}
}

// TestDetailTraduit: the detail of a registered action goes through its
// translation; that of the other actions stays as is.
func TestDetailTraduit(t *testing.T) {
	TraduireDetail("test.action", func(langue, detail string) string { return langue + ":" + detail })
	if g := Detail("en", "test.action", "x"); g != "en:x" {
		t.Errorf("détail : %q", g)
	}
	if g := Detail("en", "test.autre", "x"); g != "x" {
		t.Errorf("autre action : %q", g)
	}
}

// TestEcrireEchecBorne: one line per action and source per window, a
// ceiling for all sources together; a new window writes again.
func TestEcrireEchecBorne(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	t0 := time.Unix(1000, 0)
	b := nouvelleBorne(time.Minute, 3)
	ecrire := func(action, source string, quand time.Time) bool {
		t.Helper()
		ok, err := b.ecrire(ctx, db, nil, "x", nil, action, "d", source, quand)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !ecrire("a", "192.0.2.1", t0) || ecrire("a", "192.0.2.1", t0.Add(time.Second)) {
		t.Fatal("même source, même action : une ligne")
	}
	if !ecrire("b", "192.0.2.1", t0) {
		t.Fatal("autre action refusée")
	}
	if !ecrire("a", "192.0.2.2", t0) || ecrire("a", "192.0.2.3", t0) {
		t.Fatal("plafond de la fenêtre")
	}
	if !ecrire("a", "192.0.2.1", t0.Add(61*time.Second)) || !ecrire("a", "192.0.2.3", t0.Add(61*time.Second)) {
		t.Fatal("nouvelle fenêtre")
	}
	var n int
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal WHERE action <> ?`, ActionNonEcrits).Scan(&n)
	if n != 5 {
		t.Fatalf("%d lignes", n)
	}
	// The memory stays bounded whatever the number of sources.
	large := nouvelleBorne(time.Minute, 1<<30)
	for i := 0; i < 3*suiviesMax; i++ {
		large.permettre("a", "s"+strconv.Itoa(i), t0.Add(time.Duration(i)*time.Millisecond))
	}
	if len(large.vus) > suiviesMax {
		t.Fatalf("%d sources suivies", len(large.vus))
	}
}

// TestDroppedFailuresSummarized: the failures dropped by the ceiling of a
// window are told by one summary line, with their count per action, when
// the next window opens.
func TestDroppedFailuresSummarized(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	t0 := time.Unix(1000, 0)
	b := nouvelleBorne(time.Minute, 2)
	for i, action := range []string{"a", "a", "a", "b", "a", "b"} {
		if _, err := b.ecrire(ctx, db, nil, "x", nil, action, "d", "192.0.2."+strconv.Itoa(i), t0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.ecrire(ctx, db, nil, "x", nil, "a", "d", "192.0.2.1", t0.Add(61*time.Second)); err != nil {
		t.Fatal(err)
	}
	var detail string
	var n int
	db.QueryRowContext(ctx, `SELECT detail, (SELECT COUNT(*) FROM journal WHERE action = 'journal.failures_not_logged') FROM journal
		WHERE action = 'journal.failures_not_logged'`).Scan(&detail, &n)
	if n != 1 || detail != "4 (a 2, b 2)" {
		t.Fatalf("summary: %d %q", n, detail)
	}
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal WHERE action IN ('a', 'b')`).Scan(&n)
	if n != 3 {
		t.Fatalf("%d failure lines", n)
	}
}
