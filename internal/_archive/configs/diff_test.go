package configs

import (
	"strings"
	"testing"
)

// appliquer reconstruit a et b depuis les opérations : la comparaison
// est juste si les deux reviennent.
func appliquer(ops []Op) (a, b []string) {
	for _, o := range ops {
		switch o.Genre {
		case Egal:
			a, b = append(a, o.Texte), append(b, o.Texte)
		case Retrait:
			a = append(a, o.Texte)
		case Ajout:
			b = append(b, o.Texte)
		}
	}
	return a, b
}

// TestComparerMyers : script d'édition minimal et juste.
func TestComparerMyers(t *testing.T) {
	for _, c := range []struct {
		a, b    string
		changes int // retraits + ajouts du script minimal
	}{
		{"", "", 0},
		{"a", "a", 0},
		{"", "a\nb", 2},
		{"a\nb", "", 2},
		{"a\nb\nc", "a\nc", 1},
		{"a\nb\nc\na\nb\nb\na", "c\nb\na\nb\na\nc", 5}, // exemple de Myers (1986)
		{"x\ny\nz", "p\nq", 5},
	} {
		la, lb := decouper(c.a), decouper(c.b)
		ops := Comparer(la, lb)
		ra, rb := appliquer(ops)
		if strings.Join(ra, "\n") != strings.Join(la, "\n") || strings.Join(rb, "\n") != strings.Join(lb, "\n") {
			t.Errorf("%q → %q : reconstruction fausse", c.a, c.b)
		}
		n := 0
		for _, o := range ops {
			if o.Genre != Egal {
				n++
			}
		}
		if n != c.changes {
			t.Errorf("%q → %q : %d changements, %d attendus", c.a, c.b, n, c.changes)
		}
	}
}

// TestBlocsContexte : trois lignes de contexte autour de chaque change ;
// deux changes proches dans le même bloc, éloignés dans deux blocs.
func TestBlocsContexte(t *testing.T) {
	var a []string
	for i := 0; i < 30; i++ {
		a = append(a, "ligne "+string(rune('A'+i)))
	}
	b := append([]string(nil), a...)
	b[5] = "change 1"
	b[7] = "change 2"
	b[25] = "change 3"
	blocs := Blocs(Comparer(a, b), 3)
	if len(blocs) != 2 {
		t.Fatalf("%d blocs, 2 attendus", len(blocs))
	}
	if l := blocs[0].Lignes; l[0].Texte != "ligne C" || l[len(l)-1].Texte != "ligne K" {
		t.Errorf("premier bloc de %q à %q", l[0].Texte, l[len(l)-1].Texte)
	}
	if blocs[0].DebutA != 3 || blocs[0].DebutB != 3 {
		t.Errorf("premier bloc à %d/%d", blocs[0].DebutA, blocs[0].DebutB)
	}
	if len(Blocs(Comparer(a, a), 3)) != 0 {
		t.Error("blocs sans différence")
	}
}
