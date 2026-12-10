package executions

import (
	"fmt"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/lignes"
)

// ligne parses a structured line of the bench.
func ligne(t *testing.T, s string) lignes.Ligne {
	t.Helper()
	l, ok := lignes.Analyser(s)
	if !ok {
		t.Fatalf("ligne mal formée : %s", s)
	}
	return l
}

// TestLectureEnMemoire: the @interface and @vlan of a read launched on a
// connection are kept in memory for that connection of the box, 15 min at
// most; an execution not awaited files nothing; 64 reads at most, the
// oldest goes first.
func TestLectureEnMemoire(t *testing.T) {
	maintenant := time.Unix(1_800_000_000, 0)
	l := nouvellesLectures(func() time.Time { return maintenant })
	l.attendre("h-0001", 1, "console:console1")
	l.recevoir("h-0001", 1, []lignes.Ligne{ligne(t, `@interface nom=Gi1/0/1 etat=connected poe=on description="Caméra hall"`)})
	l.recevoir("h-0001", 1, []lignes.Ligne{ligne(t, `@vlan id=30 nom=Caméras`), ligne(t, `@equipement serie=FOC1 modele=C9200`)})
	lu, ok := l.lue(1, "console:console1")
	if !ok || len(lu.interfaces) != 1 || lu.interfaces[0].Nom != "Gi1/0/1" || len(lu.vlans) != 1 || lu.vlans[0].ID != 30 || !lu.le.Equal(maintenant) {
		t.Fatalf("lecture %+v %v", lu, ok)
	}
	if _, ok := l.lue(2, "console:console1"); ok {
		t.Fatal("lecture vue d'un autre boîtier")
	}
	// Execution not awaited, or of another box: nothing.
	l.recevoir("h-0002", 1, []lignes.Ligne{ligne(t, `@vlan id=40 nom=Autre`)})
	l.recevoir("h-0001", 2, []lignes.Ligne{ligne(t, `@vlan id=50 nom=Autre`)})
	if lu, _ := l.lue(1, "console:console1"); len(lu.vlans) != 1 {
		t.Fatalf("vlans %+v", lu.vlans)
	}
	// A new read replaces the old one.
	l.attendre("h-0003", 1, "console:console1")
	l.recevoir("h-0003", 1, []lignes.Ligne{ligne(t, `@vlan id=60 nom=Neuf`)})
	if lu, _ := l.lue(1, "console:console1"); len(lu.vlans) != 1 || lu.vlans[0].ID != 60 || len(lu.interfaces) != 0 {
		t.Fatalf("relecture %+v", lu)
	}
	// After 15 min: forgotten.
	maintenant = maintenant.Add(15*time.Minute + time.Second)
	if _, ok := l.lue(1, "console:console1"); ok {
		t.Fatal("lecture de plus de 15 min encore servie")
	}
	// Bound: 64 reads; the 65th evicts the oldest.
	for i := range lecturesMax + 1 {
		exec := fmt.Sprintf("h-%04x", 0x100+i)
		l.attendre(exec, 1, fmt.Sprintf("ssh:192.0.2.%d", i+1))
		l.recevoir(exec, 1, []lignes.Ligne{ligne(t, `@vlan id=10 nom=X`)})
		maintenant = maintenant.Add(time.Second)
	}
	if _, ok := l.lue(1, "ssh:192.0.2.1"); ok {
		t.Fatal("plus ancienne lecture gardée au-delà de la borne")
	}
	if _, ok := l.lue(1, fmt.Sprintf("ssh:192.0.2.%d", lecturesMax+1)); !ok {
		t.Fatal("dernière lecture perdue")
	}
	if n := l.taille(); n > lecturesMax {
		t.Fatalf("%d lectures gardées", n)
	}
}
