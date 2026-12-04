package passerelle

import (
	"net/http"
	"testing"
)

// TestRoutesJalon6 : POST /agent/v1/depots?origine=tftp va aux
// configurations (dépôt TFTP remonté, sans exécution), authentifié par le
// jeton d'agent ; sans ce paramètre, aux dépôts des exécutions.
func TestRoutesJalon6(t *testing.T) {
	h := hubAgents(t)
	_, jeton := h.boitier(t, "Relais-01")
	for _, c := range []struct {
		chemin, jeton string
		code          int
	}{
		{"/agent/v1/depots?origine=tftp", "", http.StatusUnauthorized},
		{"/agent/v1/depots?origine=tftp", jeton, http.StatusNotImplemented}, // bouchon de configs
		{"/agent/v1/depots", jeton, http.StatusBadRequest},                  // exécution absente
	} {
		r, err := http.NewRequest(http.MethodPost, h.srv.URL+c.chemin, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.jeton != "" {
			r.Header.Set("Authorization", "Bearer "+c.jeton)
		}
		rep, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		rep.Body.Close()
		if rep.StatusCode != c.code {
			t.Errorf("POST %s : %d, %d attendu", c.chemin, rep.StatusCode, c.code)
		}
	}
}
