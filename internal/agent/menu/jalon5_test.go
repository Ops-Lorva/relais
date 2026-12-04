package menu

import (
	"strings"
	"testing"
)

// TestMenuEntreeScripts : le menu principal propose les scripts en
// huitième entrée, sans décaler les sept premières.
func TestMenuEntreeScripts(t *testing.T) {
	ecran, l := essai(t, faux(), "8qq")
	for _, s := range []string{"7 Shell", "8 Scripts"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if len(l.appels) != 0 {
		t.Fatalf("%v", l.appels)
	}
}
