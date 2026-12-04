package passerelle

import (
	"net/http"
	"testing"
)

// TestRoutesJalon5 : téléchargement des scripts signés et des paquets de
// l'agent, dépôt des fichiers produits par les scripts, montés sur le port
// des agents et authentifiés par le jeton d'agent.
func TestRoutesJalon5(t *testing.T) {
	h := hubAgents(t)
	for _, c := range []struct{ methode, chemin string }{
		{"GET", "/agent/v1/scripts/diagnostic/1.0.0"},
		{"GET", "/agent/v1/updates/3"},
		{"POST", "/agent/v1/depots"},
	} {
		r, err := http.NewRequest(c.methode, h.srv.URL+c.chemin, nil)
		if err != nil {
			t.Fatal(err)
		}
		rep, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		rep.Body.Close()
		if rep.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s sans jeton : %d, 401 attendu", c.methode, c.chemin, rep.StatusCode)
		}
	}
}
