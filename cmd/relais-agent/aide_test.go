package main

import (
	"bytes"
	"testing"
)

// TestCommandeAideCodes : « relais-agent aide » sort avec le code de
// docs/en/scripts.md : 2 usage, 3 hors d'une exécution.
func TestCommandeAideCodes(t *testing.T) {
	defer func(s func(int)) { sortir = s }(sortir)
	t.Setenv("RELAIS_SOCKET", "")
	t.Setenv("RELAIS_JETON", "")
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"aide", "envoyer"}, 2},
		{[]string{"aide", "danser"}, 2},
		{[]string{"aide", "fin"}, 3},
	} {
		code := -1
		sortir = func(c int) { code = c }
		lancer(c.args, &bytes.Buffer{}, t.TempDir())
		if code != c.code {
			t.Errorf("%v : code %d, %d attendu", c.args, code, c.code)
		}
	}
}
