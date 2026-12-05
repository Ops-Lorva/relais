package boitiers

import (
	"strings"
	"testing"
)

// TestFicheAgentSansOperations (QA 0.6.0) : le badge « à mettre à jour »
// d'un agent 0.5.x dit que les opérations manquent ; d'un agent 0.6.x,
// que les adresses SSH manquent ; un agent 0.7.0 n'en a aucun.
func TestFicheAgentSansOperations(t *testing.T) {
	d, mux := parc(t)
	for version, titre := range map[string]string{
		"0.5.0": "En 0.6.0 : opérations et relectures indisponibles",
		"0.6.1": "En 0.7.0 : adresses SSH indisponibles",
	} {
		d.DB.Exec(`UPDATE boitiers SET version_agent = ? WHERE id = 4`, version)
		if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); !strings.Contains(html, `<span class="badge up" title="`+titre+`">à mettre à jour</span>`) {
			t.Errorf("agent %s : badge absent\n%s", version, html)
		}
	}
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.7.0' WHERE id = 4`)
	if html := faire(t, mux, lea, "GET", "/devices/4", nil).Body.String(); strings.Contains(html, "à mettre à jour") {
		t.Errorf("agent 0.7.0 : badge affiché\n%s", html)
	}
}
