package menu

import (
	"strings"
	"testing"
)

// TestMenuEntreeScripts : le menu principal propose les scripts en
// deuxième entrée, sous la console.
func TestMenuEntreeScripts(t *testing.T) {
	ecran, l := essai(t, faux(), "2qq")
	for _, s := range []string{"1 Console", "2 Scripts", "8 Shell"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if len(l.appels) != 0 {
		t.Fatalf("%v", l.appels)
	}
}
