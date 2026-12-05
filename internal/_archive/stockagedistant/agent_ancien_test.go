package stockagedistant_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/stockagedistant"
)

// TestRelireAgentAvantLeJalon6 (QA 0.6.0) : un agent 0.5.x rend les
// lignes @stockage dans la sortie brute sans les remonter ; ni relecture
// ni nettoyage ne partent vers lui, le refus dit de le mettre à jour en
// 0.6.0.
func TestRelireAgentAvantLeJalon6(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.0' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := stockagedistant.Relire(ctx, b.d, swAccueil); !errors.Is(err, stockagedistant.ErrAgentAncien) {
		t.Fatalf("Relire : %v", err)
	}
	if _, err := stockagedistant.RelirePour(ctx, b.d, lea, swAccueil); !errors.Is(err, stockagedistant.ErrAgentAncien) {
		t.Fatalf("RelirePour : %v", err)
	}
	w := b.poster("/equipment/7/storage/read", nil, lea)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "0.6.0") {
		t.Fatalf("page %d : %s", w.Code, w.Body.String())
	}
	if l := b.lancements(); len(l) != 0 {
		t.Fatalf("lancé : %+v", l)
	}
}
