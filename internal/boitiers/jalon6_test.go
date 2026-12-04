package boitiers

import (
	"strings"
	"testing"
)

// TestFicheAgentSansOperations (QA 0.6.0) : un agent 0.5.x porte sur la
// fiche le badge discret « Agent à mettre à jour », en 0.6.0 ; un agent
// antérieur à 0.5.0 garde le badge du jalon 5, un agent 0.6.0 aucun.
func TestFicheAgentSansOperations(t *testing.T) {
	d, mux := parc(t)
	badge := `<span class="badge" title="En 0.6.0 : opérations et relectures indisponibles">Agent à mettre à jour</span>`
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.0' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, badge) {
		t.Errorf("agent 0.5.0 : badge absent\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.4.0' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, badge) || !strings.Contains(html, "En 0.5.0") {
		t.Errorf("agent 0.4.0 : badges\n%s", html)
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.6.0' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, "Agent à mettre à jour") {
		t.Errorf("agent 0.6.0 : badge affiché\n%s", html)
	}
}
