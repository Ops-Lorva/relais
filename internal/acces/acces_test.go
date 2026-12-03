package acces

import "testing"

type fermeurTest struct{ appels int }

func (f *fermeurTest) FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int {
	f.appels++
	return 0
}

// TestEnregistrer : chaque Fermeur enregistré est gardé, dans l'ordre.
func TestEnregistrer(t *testing.T) {
	a, b := &fermeurTest{}, &fermeurTest{}
	Enregistrer(a)
	Enregistrer(b)
	l := fermeurs()
	if len(l) < 2 || l[len(l)-2] != Fermeur(a) || l[len(l)-1] != Fermeur(b) {
		t.Fatalf("fermeurs %v", l)
	}
}
