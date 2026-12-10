package docsite

import (
	"context"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
)

// TestPortNames: a modular panel names its ports "<slot>-<n>", padded to
// the cassette's size; a flat panel keeps its numbers.
func TestPortNames(t *testing.T) {
	e := Equipement{Type: "panneau", Ports: 18, Slots: []Slot{{ID: 1, Name: "A", Ports: 6}, {ID: 2, Name: "B"}, {ID: 3, Name: "D", Ports: 12}}}
	if !e.Modular() {
		t.Fatal("not modular")
	}
	for n, want := range map[int]string{1: "A-1", 6: "A-6", 7: "D-01", 13: "D-07", 18: "D-12", 19: "19"} {
		if got := e.PortName(n); got != want {
			t.Errorf("PortName(%d) = %q, want %q", n, got, want)
		}
	}
	for name, want := range map[string]int{"A-1": 1, "a-01": 1, " d-07 ": 13, "D-7": 13, "D-12": 18, "B-1": 0, "A-7": 0, "7": 0, "Z-1": 0, "D-": 0, "": 0} {
		if got := e.PortNumber(name); got != want {
			t.Errorf("PortNumber(%q) = %d, want %d", name, got, want)
		}
	}
	flat := Equipement{Type: "panneau", Ports: 24}
	if flat.Modular() || flat.PortName(3) != "3" || flat.PortNumber("3") != 3 || flat.PortNumber("25") != 0 || flat.PortNumber("A-1") != 0 {
		t.Error("flat panel")
	}
	// Slots left on a device that is no longer a panel name nothing.
	if (Equipement{Type: "switch", Ports: 6, Slots: e.Slots}).PortName(1) != "1" {
		t.Error("slots outside a panel")
	}
}

// slotBench creates on site 1 a switch (id 1, 4 ports) and a panel (id 2,
// flat, no port); returns what writes them.
func slotBench(t *testing.T) (*app.Deps, *app.Utilisateur, func(id int64) Equipement) {
	t.Helper()
	d, envoyer := hub(t)
	for _, f := range []map[string][]string{
		{"nom": {"SW-01"}, "type": {"switch"}, "ports": {"4"}},
		{"nom": {"ODF-01"}, "type": {"panneau"}, "ports": {"0"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != 303 {
			t.Fatalf("create: %d", w.Code)
		}
	}
	read := func(id int64) Equipement {
		t.Helper()
		e, err := LireEquipement(context.Background(), d, 1, id)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	return d, &app.Utilisateur{ID: 2, Nom: "Marc"}, read
}

// link plugs switch port n into the panel's front port.
func link(t *testing.T, d *app.Deps, u *app.Utilisateur, sw Equipement, n int, panel int64, port int) {
	t.Helper()
	ports, err := PortsDe(context.Background(), d, sw)
	if err != nil {
		t.Fatal(err)
	}
	ports[n-1].Avant = Lien{ID: panel, Port: port, Face: FaceAvant}
	if err := SavePorts(context.Background(), d, u, 1, sw, SaisiePorts{Interfaces: sw.Interfaces, Ports: ports, Principale: sw.Adresse}); err != nil {
		t.Fatal(err)
	}
}

// TestSaveSlots: cassettes give the panel its ports and their medium;
// renaming a slot keeps its cables, shrinking or removing a cassette
// unplugs the ports that disappear, on both ends, and the ports that
// follow keep theirs under their new number.
func TestSaveSlots(t *testing.T) {
	d, u, read := slotBench(t)
	ctx := context.Background()
	if err := SaveSlots(ctx, d, u, 1, read(2), []Slot{
		{Name: " A ", Ports: 6, Medium: "fibre-duplex", Destination: " Room 12 "},
		{Name: "B", Ports: 12, Medium: "fibre-duplex", Destination: "Room 14"},
		{Name: "C"},
	}); err != nil {
		t.Fatal(err)
	}
	p := read(2)
	if p.Ports != 18 || len(p.Slots) != 3 || p.Slots[0].Name != "A" || p.Slots[0].Destination != "Room 12" || p.Slots[2].Ports != 0 || p.Slots[2].Medium != "" {
		t.Fatalf("panel after slots: %+v", p)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND face = 'avant' AND support = 'fibre-duplex' AND numero BETWEEN 1 AND 18`); n != 18 {
		t.Errorf("%d ports with the cassette's medium", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_equipment_slots' AND detail = 'ODF-01 · Clinique Nord'`); n != 1 {
		t.Error("journal")
	}
	// Switch 1 → B-03 (9), switch 2 → A-5 (5), switch 3 → B-12 (18).
	link(t, d, u, read(1), 1, 2, 9)
	link(t, d, u, read(1), 2, 2, 5)
	link(t, d, u, read(1), 3, 2, 18)
	ports, err := PortsDe(ctx, d, read(1))
	if err != nil {
		t.Fatal(err)
	}
	if ports[0].Avant.PortNom != "B-03" || ports[1].Avant.PortNom != "A-5" {
		t.Errorf("link names: %q %q", ports[0].Avant.PortNom, ports[1].Avant.PortNom)
	}

	// Renamed: the cables stay.
	p = read(2)
	p.Slots[1].Name = "D"
	if err := SaveSlots(ctx, d, u, 1, p, p.Slots); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND vers_equipement_id = 2 AND ((numero = 1 AND vers_port = 9) OR (numero = 2 AND vers_port = 5) OR (numero = 3 AND vers_port = 18))`); n != 3 {
		t.Errorf("rename: %d links kept", n)
	}

	// A shrinks to 4: A-5 is unplugged, D's ports move by two with their cables.
	p = read(2)
	p.Slots[0].Ports = 4
	if err := SaveSlots(ctx, d, u, 1, p, p.Slots); err != nil {
		t.Fatal(err)
	}
	if p = read(2); p.Ports != 16 {
		t.Fatalf("ports after shrink: %d", p.Ports)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND numero = 2 AND vers_equipement_id IS NOT NULL`); n != 0 {
		t.Error("switch 2 still plugged into a vanished port")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE (equipement_id = 1 AND numero = 1 AND vers_equipement_id = 2 AND vers_port = 7 AND vers_face = 'avant')
		OR (equipement_id = 2 AND numero = 7 AND face = 'avant' AND vers_equipement_id = 1 AND vers_port = 1)
		OR (equipement_id = 1 AND numero = 3 AND vers_port = 16) OR (equipement_id = 2 AND numero = 16 AND face = 'avant' AND vers_port = 3)`); n != 4 {
		t.Errorf("shrink: %d link ends moved", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND vers_equipement_id IS NOT NULL AND numero NOT IN (7, 16)`); n != 0 {
		t.Error("panel: a stale link stays")
	}

	// D removed: its cables are undone on both ends.
	p = read(2)
	if err := SaveSlots(ctx, d, u, 1, p, []Slot{p.Slots[0], p.Slots[2]}); err != nil {
		t.Fatal(err)
	}
	if p = read(2); p.Ports != 4 || len(p.Slots) != 2 {
		t.Fatalf("after removal: %+v", p)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE vers_equipement_id IS NOT NULL`); n != 0 {
		t.Errorf("%d link ends left", n)
	}
}

// TestSlotsRefused: names are required and unique, the medium known,
// the total bounded; nothing is written.
func TestSlotsRefused(t *testing.T) {
	d, u, read := slotBench(t)
	ctx := context.Background()
	for what, l := range map[string][]Slot{
		"no name":     {{Name: " ", Ports: 6}},
		"twice":       {{Name: "A", Ports: 6}, {Name: "a", Ports: 6}},
		"long name":   {{Name: "ABCDEFGHIJKLMNOPQ"}},
		"medium":      {{Name: "A", Ports: 6, Medium: "coax"}},
		"negative":    {{Name: "A", Ports: -1}},
		"total":       {{Name: "A", Ports: 96}, {Name: "B", Ports: 96}},
		"destination": {{Name: "A", Destination: string(make([]byte, 81))}},
	} {
		var refused ErrSaisie
		if err := SaveSlots(ctx, d, u, 1, read(2), l); !errors.As(err, &refused) {
			t.Errorf("%s: %v", what, err)
		}
	}
	var refused ErrSaisie
	if err := SaveSlots(ctx, d, u, 1, read(1), []Slot{{Name: "A", Ports: 6}}); !errors.As(err, &refused) {
		t.Errorf("slots on a switch: %v", err)
	}
	if p := read(2); p.Modular() || p.Ports != 0 {
		t.Error("written after a refusal")
	}
}

// TestFlatToModular: the documented ports of a flat panel keep their
// number, hence their cables, when it receives its first cassettes.
func TestFlatToModular(t *testing.T) {
	d, u, read := slotBench(t)
	ctx := context.Background()
	p := read(2)
	if err := SavePorts(ctx, d, u, 1, p, SaisiePorts{Ports: []Port{{Support: "rj45"}, {Support: "rj45"}, {Support: "rj45"}}}); err != nil {
		t.Fatal(err)
	}
	link(t, d, u, read(1), 1, 2, 2)
	link(t, d, u, read(1), 2, 2, 3)
	if err := SaveSlots(ctx, d, u, 1, read(2), []Slot{{Name: "A", Ports: 2, Medium: "rj45"}}); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE vers_equipement_id IS NOT NULL`); n != 2 {
		t.Errorf("%d link ends, want switch 1 ↔ A-2 only", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND numero = 1 AND vers_port = 2`); n != 1 {
		t.Error("A-2 lost its cable")
	}
	// No slot left: the panel is flat again, without ports.
	if err := SaveSlots(ctx, d, u, 1, read(2), nil); err != nil {
		t.Fatal(err)
	}
	if p := read(2); p.Modular() || p.Ports != 0 {
		t.Errorf("after the last slot: %+v", p)
	}
}

// TestModularPortsFixed: the ports list of a modular panel documents its
// ports but neither adds nor removes any, and their medium is the
// cassette's.
func TestModularPortsFixed(t *testing.T) {
	d, u, read := slotBench(t)
	ctx := context.Background()
	if err := SaveSlots(ctx, d, u, 1, read(2), []Slot{{Name: "A", Ports: 2, Medium: "fibre-duplex"}}); err != nil {
		t.Fatal(err)
	}
	p := read(2)
	ports, err := PortsDe(ctx, d, p)
	if err != nil {
		t.Fatal(err)
	}
	var refused ErrSaisie
	if err := SavePorts(ctx, d, u, 1, p, SaisiePorts{Ports: append(ports, Port{})}); !errors.As(err, &refused) {
		t.Errorf("added port: %v", err)
	}
	if err := SavePorts(ctx, d, u, 1, p, SaisiePorts{Ports: ports[1:]}); !errors.As(err, &refused) {
		t.Errorf("removed port: %v", err)
	}
	ports[0].Libelle, ports[0].Support = "Spare", "rj45"
	if err := SavePorts(ctx, d, u, 1, p, SaisiePorts{Ports: ports}); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND numero = 1 AND face = 'avant' AND libelle = 'Spare' AND support = 'fibre-duplex'`); n != 1 {
		t.Error("label or medium")
	}
	// The sheet's port count stays the cassettes'.
	p.Ports = 10
	if _, err := SaveEquipment(ctx, d, u, 1, p, true); !errors.As(err, &refused) {
		t.Errorf("port count of a modular panel: %v", err)
	}
	if _, err := SaveEquipment(ctx, d, u, 1, read(2), false); err != nil {
		t.Errorf("sheet saved: %v", err)
	}
}
