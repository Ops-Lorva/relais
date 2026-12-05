package executions

import (
	"context"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestLanceurParGroupe : les droits du lanceur d'une exécution (rangement
// de ses dépôts) comptent les sites de ses groupes, une fois chacun.
func TestLanceurParGroupe(t *testing.T) {
	b := nouveauBanc(t)
	g := apptest.AccorderGroupe(t, b.d.DB, 2, "Tout", 1, 2)
	u, _, err := lanceur(context.Background(), b.d, 2)
	if err != nil || u == nil || !slices.Equal(u.Sites, []int64{1, 2}) {
		t.Fatalf("par groupe : %+v %v", u, err)
	}
	apptest.ArchiverGroupe(t, b.d.DB, g)
	u, _, err = lanceur(context.Background(), b.d, 2)
	if err != nil || u == nil || !slices.Equal(u.Sites, []int64{2}) {
		t.Fatalf("groupe archivé : %+v %v", u, err)
	}
}
