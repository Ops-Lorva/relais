package executions

import (
	"net/http"
	"testing"
)

// TestOngletScriptsSansDroit: without scripts.lancer, the Scripts tab and
// a script's form answer 403 by direct address.
func TestOngletScriptsSansDroit(t *testing.T) {
	b := nouveauBanc(t)
	// Zoé: the Technician's rights but scripts.lancer, on Léa's site.
	for _, q := range []string{
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (60, 'Sans scripts', 1)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) SELECT 60, droit, 1 FROM groupe_droits WHERE groupe_id = 2 AND droit <> 'scripts.lancer'`,
		`INSERT INTO utilisateurs (id, email, nom, role, groupe_droits_id, mdp_hash, cree_le, tous_sites, langue) VALUES (9, 'zoe@example.test', 'Zoé', 'technicien', 60, 'x', 0, 0, 'en')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (9, 1)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sans := *lea
	sans.ID = 9
	for _, chemin := range []string{"/devices/1/scripts", "/devices/1/scripts/10"} {
		if w := obtenir(b.hub(&sans), chemin); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", chemin, w.Code)
		}
		if w := obtenir(b.hub(lea), chemin); w.Code != http.StatusOK {
			t.Errorf("%s with the right: %d", chemin, w.Code)
		}
	}
}
