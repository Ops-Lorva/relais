package journal

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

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

// TestDetailTraduit : le détail d'une action enregistrée passe par sa
// traduction ; celui des autres actions reste tel quel.
func TestDetailTraduit(t *testing.T) {
	TraduireDetail("test.action", func(langue, detail string) string { return langue + ":" + detail })
	if g := Detail("en", "test.action", "x"); g != "en:x" {
		t.Errorf("détail : %q", g)
	}
	if g := Detail("en", "test.autre", "x"); g != "x" {
		t.Errorf("autre action : %q", g)
	}
}
