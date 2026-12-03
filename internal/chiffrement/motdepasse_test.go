package chiffrement

import (
	"regexp"
	"testing"
)

func TestMotDePasseAleatoire(t *testing.T) {
	format := regexp.MustCompile(`^[A-Za-z0-9]{16}$`)
	vus := map[string]bool{}
	for range 50 {
		m, err := MotDePasseAleatoire(16)
		if err != nil {
			t.Fatal(err)
		}
		if !format.MatchString(m) {
			t.Fatalf("format : %q", m)
		}
		if vus[m] {
			t.Fatalf("tirage répété : %q", m)
		}
		vus[m] = true
	}
}
