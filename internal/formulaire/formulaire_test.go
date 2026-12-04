package formulaire

import (
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// TestChampsReservesHorsManifeste : les champs ajoutés par le formulaire
// ne peuvent pas être les id d'un paramètre du manifeste.
func TestChampsReservesHorsManifeste(t *testing.T) {
	for _, id := range []string{ChampConnexion, ChampDestination} {
		y := "nom: x\npublic: technicien\nexecutable: run.sh\nparametres:\n  - id: " + id + "\n    type: texte\n"
		if _, err := manifeste.Lire([]byte(y)); err == nil || !strings.Contains(err.Error(), "id") {
			t.Errorf("paramètre %s accepté : %v", id, err)
		}
	}
}
