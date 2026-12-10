package aide

import (
	"errors"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// sessionVers returns a session connected to fake device f through a
// pipe.
func sessionVers(t *testing.T, nature string, f *fauxEquipement) *session {
	t.Helper()
	a, b := net.Pipe()
	go func() {
		f.servir(b)
		b.Close()
	}()
	s := nouvelleSession(nature, a)
	t.Cleanup(func() { s.fermer() })
	return s
}

func attendre(t *testing.T, s *session, motif string, delai time.Duration) (string, error) {
	t.Helper()
	var b strings.Builder
	err := s.attendre(regexp.MustCompile(motif), delai, func(l string) { b.WriteString(l) })
	return b.String(), err
}

// TestInvitePaginee: the output is returned up to the prompt, "--More--"
// is skipped automatically (space sent) and does not appear, nor do its
// erasures.
func TestInvitePaginee(t *testing.T) {
	f := &fauxEquipement{}
	s := sessionVers(t, "ssh", f)
	if out, err := attendre(t, s, MotifInvite, 5*time.Second); err != nil || !strings.HasSuffix(out, "Switch>\n") {
		t.Fatalf("première invite : %q %v", out, err)
	}
	if err := s.envoyer("show running-config"); err != nil {
		t.Fatal(err)
	}
	out, err := attendre(t, s, MotifInvite, 5*time.Second)
	if err != nil {
		t.Fatalf("%q : %v", out, err)
	}
	lignes := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if lignes[0] != "show running-config" || lignes[len(lignes)-1] != "Switch>" || lignes[len(lignes)-2] != "end" {
		t.Fatalf("sortie : %q", out)
	}
	for i := 1; i <= 25; i++ {
		if !slices.Contains(lignes, "ligne "+strconv.Itoa(i)) {
			t.Fatalf("ligne %d absente : %q", i, out)
		}
	}
	if strings.Contains(out, "More") || strings.ContainsAny(out, "\b\r") || len(lignes) != 28 {
		t.Fatalf("pagination visible : %q", out)
	}
	if n := strings.Count(strings.Join(f.recu(), "\n"), "< >"); n != 2 {
		t.Fatalf("%d espaces de pagination, 2 attendues : %q", n, f.recu())
	}
}

// TestInviteDelai: without the expected prompt, code 1 at the timeout,
// what arrived is written anyway.
func TestInviteDelai(t *testing.T) {
	s := sessionVers(t, "ssh", &fauxEquipement{})
	debut := time.Now()
	out, err := attendre(t, s, `rommon [0-9]+ >`, 400*time.Millisecond)
	if !errors.Is(err, errDelai) || !strings.Contains(out, "Switch>") {
		t.Fatalf("%q %v", out, err)
	}
	if d := time.Since(debut); d > 3*time.Second {
		t.Fatalf("délai tenu en %v", d)
	}
}

// TestInviteSecretMasque: the echo of a secret line is masked.
func TestInviteSecretMasque(t *testing.T) {
	s := sessionVers(t, "ssh", &fauxEquipement{})
	attendre(t, s, MotifInvite, 5*time.Second)
	if err := s.envoyerSecret("username x secret S3cr3t!"); err != nil {
		t.Fatal(err)
	}
	out, err := attendre(t, s, MotifInvite, 5*time.Second)
	if err != nil || strings.Contains(out, "S3cr3t!") || !strings.Contains(out, Masque) {
		t.Fatalf("%q %v", out, err)
	}
}
