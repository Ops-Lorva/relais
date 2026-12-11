package mcp

import (
	"net/http"
	"testing"

	"github.com/Ops-Lorva/relais/internal/store"
)

// A client account cannot be given an API key; one that would exist
// anyway (written past the schema's guard) opens nothing.
func TestClientAccountHasNoMCP(t *testing.T) {
	d, h, _ := banc(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le, client) VALUES (9, 'client@example.test', 'Client', 'technicien', 0, '!', 1, 1)`,
		`INSERT INTO client_sites (user_id, site_id, granted_at) VALUES (9, 1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	const cle = "rel_cle_client_de_test_0123456789abcdef"
	if _, err := d.DB.Exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (9, 'IA', ?, 1)`, store.HashJeton(cle)); err == nil {
		t.Fatal("API key written for a client account")
	}
	if _, err := d.DB.Exec(`DROP TRIGGER cles_api_pas_client`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (9, 'IA', ?, 1)`, store.HashJeton(cle)); err != nil {
		t.Fatal(err)
	}
	w := poster(h, cle, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("client's key on /mcp: %d %s", w.Code, w.Body.String())
	}
}
