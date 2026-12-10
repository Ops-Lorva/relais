package scripts

import (
	"strings"
	"testing"
)

// lignesDe passes morceaux through a splitter and returns the emitted
// lines.
func lignesDe(m *masque, morceaux ...string) []string {
	var l []string
	d := nouveauDecoupeur(m, func(s string) { l = append(l, s) })
	for _, x := range morceaux {
		d.ecrire([]byte(x))
	}
	d.fermer()
	return l
}

// TestMasquageCoupe: a secret cut between two reads, or in the middle of
// a line that is too long and forcibly cut, is masked anyway.
func TestMasquageCoupe(t *testing.T) {
	m := nouveauMasque([]string{"Sup3r-Secret!"})
	l := lignesDe(m, "mot de passe : Sup3", "r-Sec", "ret! fin\nsuite\n")
	if len(l) != 2 || l[0] != "mot de passe : "+Masque+" fin" || l[1] != "suite" {
		t.Fatalf("lignes %q", l)
	}

	// A line without an ending, longer than the limit: forcibly cut, without
	// ever cutting the secret.
	for decalage := 0; decalage < 20; decalage++ {
		d := []string{}
		dec := nouveauDecoupeur(m, func(s string) { d = append(d, s) })
		dec.limite = 64
		texte := strings.Repeat("x", 50+decalage) + "Sup3r-Secret!" + strings.Repeat("y", 70)
		for i := 0; i < len(texte); i += 7 {
			dec.ecrire([]byte(texte[i:min(i+7, len(texte))]))
		}
		dec.fermer()
		tout := strings.Join(d, "")
		if strings.Contains(tout, "Sup3") || strings.Count(tout, Masque) != 1 {
			t.Fatalf("décalage %d : %q", decalage, d)
		}
		for _, x := range d {
			if len(x) > 64+len(Masque) {
				t.Fatalf("morceau de %d octets", len(x))
			}
		}
	}
}

// TestMasquageFormesEchappees: the common escaped forms of a secret are
// masked too, and each line of a multi-line secret (SSH key).
func TestMasquageFormesEchappees(t *testing.T) {
	secret := `p@ss w"rd/é&<x>'\`
	m := nouveauMasque([]string{secret, "-----BEGIN KEY-----\nAAAAB3NzaC1yc2E\n-----END KEY-----\n", ""})
	for _, forme := range []string{
		secret,
		`p@ss w\"rd/é&<x>'\\`,                // JSON, Go
		`p@ss w\"rd/é\u0026\u003cx\u003e'\\`, // JSON with HTML escaping
		`p%40ss+w%22rd%2F%C3%A9%26%3Cx%3E%27%5C`,
		`p@ss%20w%22rd%2F%C3%A9&%3Cx%3E%27%5C`,
		`p@ss w&#34;rd/é&amp;&lt;x&gt;&#39;\`,
		`p@ss\ w\"rd/é\&\<x\>\'\\`,
		`p@ss w"rd/é&<x>'\''\`,
	} {
		if got := m.remplacer("avant " + forme + " après"); got != "avant "+Masque+" après" {
			t.Errorf("forme %q : %q", forme, got)
		}
	}
	if got := m.remplacer("clé AAAAB3NzaC1yc2E ici"); got != "clé "+Masque+" ici" {
		t.Errorf("ligne de clé : %q", got)
	}
	if got := nouveauMasque(nil).remplacer("rien"); got != "rien" {
		t.Errorf("sans secret : %q", got)
	}
}
