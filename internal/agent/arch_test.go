package agent

import "testing"

func TestArchPaquet(t *testing.T) {
	for _, c := range []struct{ goarch, goarm, att string }{
		{"amd64", "", "amd64"},
		{"arm64", "", "arm64"},
		{"arm", "7", "armhf"},
		{"arm", "7,hardfloat", "armhf"},
		{"arm", "7,softfloat", "arm"},
		{"arm", "6", "arm"},
		{"arm", "", "arm"},
		{"riscv64", "", "riscv64"},
	} {
		if a := archPaquet(c.goarch, c.goarm); a != c.att {
			t.Errorf("archPaquet(%q, %q) = %q, %q attendu", c.goarch, c.goarm, a, c.att)
		}
	}
}

// TestBonjourArch: bonjour carries the architecture of the agent package.
func TestBonjourArch(t *testing.T) {
	f, _, _ := banc(t)
	if b := f.Bonjour("relais-04"); b.Arch == "" || b.Arch != ArchPaquet() {
		t.Fatalf("bonjour arch = %q, %q attendu", b.Arch, ArchPaquet())
	}
}
