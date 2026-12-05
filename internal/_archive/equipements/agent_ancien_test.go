package equipements

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// TestRelectureAgentAvantLeJalon6 (QA 0.6.0) : un agent 0.5.x lance le
// script mais rend les lignes @equipement… dans la sortie brute, sans
// les remonter. Aucune relecture automatique ne part vers lui, quel que
// soit le nombre de tours ; « Relire » est refusé (409, agent à mettre
// à jour en 0.6.0).
func TestRelectureAgentAvantLeJalon6(t *testing.T) {
	b := nouveauBanc(t)
	b.publierInventaire()
	ctx := context.Background()
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW version=15.2(7)E9`)
	b.clore("h-1")
	id := b.id("FOC1")
	if _, err := b.d.DB.Exec(`UPDATE ports_console SET repond = 1 WHERE port_id = 'console2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.0' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}

	p := nouveauPlanificateur(b.d)
	t0 := time.Now()
	for _, x := range []time.Duration{0, time.Minute, 20 * time.Minute, time.Hour} {
		p.tour(ctx, t0.Add(x))
	}
	if l := b.lancements(); len(l) != 0 {
		t.Fatalf("relectures automatiques vers un agent 0.5.0 : %+v", l)
	}

	if _, err := RelirePour(ctx, b.d, lea, id, manifeste.RoleInventaire); !errors.Is(err, ErrAgentAncien) {
		t.Fatalf("Relire : %v", err)
	}
	if _, err := Relire(ctx, b.d, id, manifeste.RoleInventaire, nil); !errors.Is(err, ErrAgentAncien) {
		t.Fatalf("relecture automatique : %v", err)
	}
	w := b.faire(lea, http.MethodPost, fmt.Sprintf("/equipment/%d/reread", id), url.Values{})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "0.6.0") {
		t.Fatalf("Relire %d : %s", w.Code, w.Body.String())
	}
	if l := b.lancements(); len(l) != 0 {
		t.Fatalf("lancé : %+v", l)
	}
}
