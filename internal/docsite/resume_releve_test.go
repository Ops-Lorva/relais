package docsite

import "testing"

// The overview's counter leads to the survey of the only network concerned.
func TestCheminReleve(t *testing.T) {
	r := ResumeReseau{Chemin: "/sites/1/networks/3"}
	if r.CheminReleve() != "/sites/1/networks/3?vue=releve" {
		t.Error(r.CheminReleve())
	}
}
