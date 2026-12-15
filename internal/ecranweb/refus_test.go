package ecranweb

import (
	"errors"
	"testing"
)

// TestCleRefus: a refusal the agent names gets its own message; any other
// failure says the opening failed, not that the box has no web screen.
func TestCleRefus(t *testing.T) {
	for err, veut := range map[error]string{
		errors.New("agent : cible refusée"):          "web.end.refused",
		errors.New("agent : écran web occupé"):       "web.end.busy",
		errors.New("agent : écran web indisponible"): "web.end.unavailable",
		errors.New("dial tcp: connection reset"):     "web.end.failed",
		errors.New(""):                               "web.end.failed",
	} {
		if cle := cleRefus(err); cle != veut {
			t.Errorf("%q: %s, want %s", err, cle, veut)
		}
	}
}
