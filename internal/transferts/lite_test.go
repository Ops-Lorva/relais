package transferts_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/transferts"
)

// TestLitePrepareRefused: a lite box serves no file; the preparation is
// refused without recording or sending anything.
func TestLitePrepareRefused(t *testing.T) {
	d, fa, _ := banc(t)
	d.DB.Exec(`UPDATE boitiers SET mode = ? WHERE id = 4`, agentproto.ModeLite)
	fa.SetLite(4, agentproto.CapShell)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 1024)))
	if _, err := transferts.Preparer(context.Background(), d, bruno, 4, id, 2*time.Hour); !errors.Is(err, transferts.ErrLite) {
		t.Fatalf("preparation on a lite box: %v", err)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM transferts`).Scan(&n)
	if n != 0 || len(fa.Envois()) != 0 {
		t.Fatalf("%d transfer(s), %d message(s)", n, len(fa.Envois()))
	}
}
