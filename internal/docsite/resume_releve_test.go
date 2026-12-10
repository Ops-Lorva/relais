package docsite

import "testing"

// Le compteur de l'aperçu mène au relevé du seul réseau concerné.
func TestCheminReleve(t *testing.T) {
	r := ResumeReseau{Chemin: "/sites/1/networks/3"}
	if r.CheminReleve() != "/sites/1/networks/3?vue=releve" {
		t.Error(r.CheminReleve())
	}
}
