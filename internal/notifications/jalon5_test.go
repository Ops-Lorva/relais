package notifications

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestLiensJalon5 : un échec d'exécution mène à l'exécution, un échec de
// mise à jour aux réglages de l'agent, une clé non reconnue au boîtier.
func TestLiensJalon5(t *testing.T) {
	b := int64(4)
	for _, c := range []struct {
		e    evenements.Evenement
		lien string
	}{
		{evenements.Evenement{Type: evenements.ExecutionEchec, BoitierID: &b, Detail: map[string]string{"execution": "x-1"}}, "/executions/x-1"},
		{evenements.Evenement{Type: evenements.ExecutionEchec, BoitierID: &b}, "/devices/4"},
		{evenements.Evenement{Type: evenements.MajAgentEchec, BoitierID: &b}, "/settings/agent"},
		{evenements.Evenement{Type: evenements.CleNonReconnue, BoitierID: &b}, "/devices/4"},
	} {
		if got := lien(c.e); got != c.lien {
			t.Errorf("%s : %q, %q attendu", c.e.Type, got, c.lien)
		}
	}
}
