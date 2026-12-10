package fiche

import (
	"context"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

func TestBoxHeaderLite(t *testing.T) {
	d := donnees(t)
	d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 4`)
	d.Agents.(*apptest.FauxAgents).Connecter(4)
	tb, err := Boitier(context.Background(), d, admin, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !tb.Lite {
		t.Fatal("Lite = false for a lite box")
	}
	// No web screen on a lite box, whatever the rights.
	if tb.Web {
		t.Error("Web tab open on a lite box")
	}
	if !tb.Terminal || !tb.Outils {
		t.Errorf("Terminal=%v Outils=%v: the lite box keeps them", tb.Terminal, tb.Outils)
	}

	full, err := Boitier(context.Background(), d, admin, 2)
	if err != nil {
		t.Fatal(err)
	}
	if full.Lite || !full.Web {
		t.Errorf("full box: Lite=%v Web=%v", full.Lite, full.Web)
	}
}
