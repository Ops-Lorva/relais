package aide

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestConsoleLogin: Username:, Password:, >, enable, then the # prompt.
func TestConsoleLogin(t *testing.T) {
	f := &fauxEquipement{login: true, utilisateur: "admin", mdp: "mdp", enable: "en"}
	s := sessionVers(t, "console", f)
	if err := s.login(map[string]string{"USER": "admin", "PASS": "mdp", "ENABLE": "en"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.envoyer("show run"); err != nil {
		t.Fatal(err)
	}
	if out, err := attendre(t, s, MotifInvite, 5*time.Second); err != nil || !strings.HasSuffix(out, "Switch#\n") {
		t.Fatalf("après login : %q %v", out, err)
	}
	if r := f.recu(); !slices.Contains(r, "enable") || !slices.Contains(r, "en") {
		t.Fatalf("reçu : %q", r)
	}
}

// TestConsoleLoginRefuse: password or enable refused, clean and quick
// failure "identifiant refusé par l'équipement".
func TestConsoleLoginRefuse(t *testing.T) {
	for _, c := range []struct {
		nom string
		id  map[string]string
	}{
		{"mot de passe", map[string]string{"USER": "admin", "PASS": "faux", "ENABLE": "en"}},
		{"enable", map[string]string{"USER": "admin", "PASS": "mdp", "ENABLE": "faux"}},
		{"sans identifiant", map[string]string{}},
	} {
		t.Run(c.nom, func(t *testing.T) {
			s := sessionVers(t, "console", &fauxEquipement{login: true, utilisateur: "admin", mdp: "mdp", enable: "en"})
			debut := time.Now()
			err := s.login(c.id, 5*time.Second)
			if !errors.Is(err, ErrIdentifiantRefuse) || err.Error() != "identifiant refusé par l'équipement" {
				t.Fatalf("%v", err)
			}
			if d := time.Since(debut); d > 3*time.Second {
				t.Fatalf("refus en %v", d)
			}
		})
	}
}

// TestLoginSansDemande: a session already open (SSH) goes straight to
// enable; already in privileged mode, nothing is sent.
func TestLoginSansDemande(t *testing.T) {
	f := &fauxEquipement{enable: "en"}
	s := sessionVers(t, "ssh", f)
	if err := s.login(map[string]string{"USER": "admin", "PASS": "mdp", "ENABLE": "en"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if r := f.recu(); !slices.Equal(r, []string{"enable", "en"}) {
		t.Fatalf("reçu : %q", r)
	}
	if err := s.login(map[string]string{"USER": "admin", "PASS": "mdp", "ENABLE": "en"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}
