package scripts

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestLireEtape : « @etape N ok|ko message », N dans les étapes du
// manifeste ; une ligne mal formée est une ligne ordinaire.
func TestLireEtape(t *testing.T) {
	for _, c := range []struct {
		ligne string
		ok    bool
		e     agentproto.ExecutionEtat
	}{
		{"@etape 1 ok config lue", true, agentproto.ExecutionEtat{Etape: 1, Statut: "ok", Message: "config lue"}},
		{"@etape 2 ko", true, agentproto.ExecutionEtat{Etape: 2, Statut: "ko"}},
		{"@etape 3", true, agentproto.ExecutionEtat{Etape: 3, Statut: "encours"}},
		{"@etape 3 encours   on avance  ", true, agentproto.ExecutionEtat{Etape: 3, Statut: "encours", Message: "on avance"}},
		{"@etape 4 ok", false, agentproto.ExecutionEtat{}},
		{"@etape 0 ok", false, agentproto.ExecutionEtat{}},
		{"@etape x ok", false, agentproto.ExecutionEtat{}},
		{"@etape 1 fini", false, agentproto.ExecutionEtat{}},
		{"@etape1 ok", false, agentproto.ExecutionEtat{}},
		{" @etape 1 ok", false, agentproto.ExecutionEtat{}},
		{"bonjour", false, agentproto.ExecutionEtat{}},
	} {
		e, ok := lireEtape(c.ligne, 3)
		if ok != c.ok || e != c.e {
			t.Errorf("%q : %+v %v", c.ligne, e, ok)
		}
	}
}
