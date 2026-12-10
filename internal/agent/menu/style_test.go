package menu

import (
	"strings"
	"testing"
)

func envDe(m map[string]string) func(string) string {
	return func(c string) string { return m[c] }
}

// TestStyleDepuisEnv: colour depth and character set read from the
// session's environment.
func TestStyleDepuisEnv(t *testing.T) {
	cas := []struct {
		env      map[string]string
		couleurs int
		utf8     bool
	}{
		{map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor", "LANG": "fr_FR.UTF-8"}, 24, true},
		{map[string]string{"TERM": "xterm-256color", "COLORTERM": "24bit", "LC_ALL": "C.utf8"}, 24, true},
		{map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"}, 256, true},
		{map[string]string{"TERM": "xterm", "LANG": "C"}, 16, false},
		{map[string]string{"TERM": "linux"}, 16, false},
		{map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor", "NO_COLOR": "1", "LANG": "fr_FR.UTF-8"}, 0, true},
		{map[string]string{"TERM": "dumb", "COLORTERM": "truecolor"}, 0, false},
		// LC_ALL takes precedence over LC_CTYPE, which takes precedence over
		// LANG.
		{map[string]string{"TERM": "xterm", "LC_ALL": "C", "LANG": "fr_FR.UTF-8"}, 16, false},
		{map[string]string{"TERM": "xterm", "LC_CTYPE": "fr_FR.UTF-8", "LANG": "C"}, 16, true},
	}
	for _, c := range cas {
		s := styleDepuis(envDe(c.env))
		if s.couleurs != c.couleurs || s.utf8 != c.utf8 {
			t.Errorf("%v : %d couleurs, utf8 %v ; attendu %d, %v", c.env, s.couleurs, s.utf8, c.couleurs, c.utf8)
		}
	}
}

// TestCouleursDuHub: the colours of the hub's dark theme, in 24 bits,
// approximated in 256 and in 16 colours.
func TestCouleursDuHub(t *testing.T) {
	s24 := style{couleurs: 24, utf8: true}
	for _, c := range []struct {
		t       ton
		attendu string
	}{
		{tonAccent, "\x1b[38;2;76;168;224m"},
		{tonOK, "\x1b[38;2;53;191;110m"},
		{tonAttention, "\x1b[38;2;240;179;58m"},
		{tonErreur, "\x1b[38;2;232;98;98m"},
		{tonAttenue, "\x1b[38;2;147;163;174m"},
	} {
		if got := s24.teinte(c.t, "x"); got != c.attendu+"x"+ansiNormal {
			t.Errorf("ton %d : %q", c.t, got)
		}
	}
	if got := s24.ruban(" Relai-01 "); got != "\x1b[48;2;244;210;60m\x1b[38;2;17;17;17m Relai-01 "+ansiNormal {
		t.Errorf("ruban : %q", got)
	}
	if n := proche256(0xF4, 0xD2, 0x3C); n != 221 {
		t.Errorf("jaune du ruban : %d", n)
	}
	if n := proche256(0x93, 0xA3, 0xAE); n < 232 && n != 109 && n != 110 && n != 145 {
		t.Errorf("gris atténué : %d", n)
	}
	s256 := style{couleurs: 256}
	if got := s256.teinte(tonOK, "x"); !strings.HasPrefix(got, "\x1b[38;5;") {
		t.Errorf("256 : %q", got)
	}
	s16 := style{couleurs: 16}
	for _, c := range []struct {
		t       ton
		attendu string
	}{{tonOK, "\x1b[32m"}, {tonAttention, "\x1b[33m"}, {tonErreur, "\x1b[31m"}, {tonAttenue, "\x1b[90m"}, {tonAccent, "\x1b[94m"}} {
		if got := s16.teinte(c.t, "x"); got != c.attendu+"x"+ansiNormal {
			t.Errorf("16 couleurs, ton %d : %q", c.t, got)
		}
	}
	if got := s16.ruban("r"); got != "\x1b[43m\x1b[30mr"+ansiNormal {
		t.Errorf("ruban en 16 couleurs : %q", got)
	}
}

// TestSansCouleur: NO_COLOR or TERM=dumb, no colour sequence; ribbon and
// selection in reverse video, dots as signs.
func TestSansCouleur(t *testing.T) {
	s := style{utf8: true}
	if got := s.teinte(tonOK, "x"); got != "x" {
		t.Errorf("teinte : %q", got)
	}
	if got := s.ruban(" r "); got != ansiInverse+" r "+ansiNormal {
		t.Errorf("ruban : %q", got)
	}
	signes := map[ton]string{tonOK: "+", tonAttention: "!", tonErreur: "x", tonEteint: "-"}
	for to, signe := range signes {
		if got := s.pastille(to); got != signe {
			t.Errorf("pastille %d : %q", to, got)
		}
	}
	if got := (style{couleurs: 24, utf8: true}).pastille(tonOK); got != "\x1b[38;2;53;191;110m●"+ansiNormal {
		t.Errorf("pastille en couleur : %q", got)
	}
}

// TestRepliASCII: outside a UTF-8 locale, the interface's symbols have a
// one-character equivalent, to keep the alignment.
func TestRepliASCII(t *testing.T) {
	s := style{couleurs: 24}
	got := s.texte("● ▌ · ↑↓ › ✓ ✗ ○ • — …")
	if got != "* > - ^v > + x o * - ." {
		t.Fatalf("%q", got)
	}
	if s := (style{utf8: true}).texte("● ·"); s != "● ·" {
		t.Fatalf("UTF-8 : %q", s)
	}
}

func TestLargeurVisible(t *testing.T) {
	s := style{couleurs: 24, utf8: true}
	l := s.teinte(tonAccent, "1 Console") + "  " + s.ruban("é")
	if n := visible(l); n != 12 {
		t.Fatalf("%d", n)
	}
	if got := tronquer("Bonjour le monde", 8); got != "Bonjour…" {
		t.Fatalf("%q", got)
	}
	if got := tronquer("court", 8); got != "court" {
		t.Fatalf("%q", got)
	}
}
