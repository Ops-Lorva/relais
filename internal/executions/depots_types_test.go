package executions

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestDepotType : un dépôt typé (relais_deposer --type) reste attaché à
// l'exécution et devient en plus une version de configuration de
// l'équipement joint ; un type inconnu est refusé ; sans type, aucune
// configuration.
func TestDepotType(t *testing.T) {
	b := nouveauBanc(t)
	h := HandlerDepots(b.d)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.d.DB.Exec(`UPDATE executions SET connexion = 'ssh:192.0.2.2' WHERE id = ?`, id)
	config := []byte("hostname sw-coeur\nenable secret 9 $9$abc\n")
	typé := func(nom, typ string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/agent/v1/depots", strings.NewReader(string(config)))
		r.Header.Set("Authorization", "Bearer jeton-1")
		r.Header.Set(agentproto.EnteteExecution, id)
		r.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
		r.Header.Set(agentproto.EnteteSHA256, somme(config))
		r.Header.Set(agentproto.EnteteTypeDepot, typ)
		return servir(h, r)
	}
	if w := typé("bizarre.txt", "brouillon"); w.Code != http.StatusBadRequest {
		t.Fatalf("type inconnu : %d", w.Code)
	}
	if w := typé("running.txt", agentproto.TypeDepotRunning); w.Code != http.StatusCreated {
		t.Fatalf("dépôt typé : %d %s", w.Code, w.Body.String())
	}
	if w := deposer(h, "jeton-1", id, "rapport.md", "", config, somme(config)); w.Code != http.StatusCreated {
		t.Fatalf("dépôt sans type : %d", w.Code)
	}
	var depots, configs int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM depots WHERE execution_id = ?`, id).Scan(&depots)
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM configs c JOIN equipements e ON e.id = c.equipement_id
		WHERE e.serie = 'FOC1' AND c.type = 'running' AND c.execution_id = ? AND c.origine = 'script'`, id).Scan(&configs)
	if depots != 2 || configs != 1 {
		t.Fatalf("%d dépôt(s), %d configuration(s) ; 2 et 1 attendus", depots, configs)
	}
}
