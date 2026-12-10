package docsite

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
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
func slotBench(t *testing.T) (*app.Deps, *app.Utilisateur, func(id int64) Equipement, func(methode, chemin string, f url.Values, qui string) *httptest.ResponseRecorder) {
	t.Helper()
	d, envoyer := hub(t)
	for _, f := range []url.Values{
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
	return d, &app.Utilisateur{ID: 2, Nom: "Marc"}, read, envoyer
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
	d, u, read, _ := slotBench(t)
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
	d, u, read, _ := slotBench(t)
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
	d, u, read, _ := slotBench(t)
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
	d, u, read, _ := slotBench(t)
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

// TestSlotsSheet: the panel's sheet lists its slots and adds them by
// series; its ports are named by slot and grouped under their cassette;
// another device is patched to a port by its name.
func TestSlotsSheet(t *testing.T) {
	d, envoyer := hub(t)
	for _, f := range []url.Values{
		{"nom": {"ODF-01"}, "type": {"panneau"}, "ports": {"0"}},
		{"nom": {"SW-01"}, "type": {"switch"}, "ports": {"4"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("create: %d", w.Code)
		}
	}
	corps := envoyer("GET", "/sites/1/equipment/1", nil, "marc").Body.String()
	contient(t, "flat panel", corps, `id="slots"`, `action="/sites/1/equipment/1/slots"`, `name="ajout_sn" value="A"`, "Aucun emplacement")
	// A–C: 6 duplex LC; D–H: 12; J–M empty.
	posted := url.Values{"slots": {"0"}}
	for _, add := range []struct{ count, first, ports, medium string }{{"3", "A", "6", "fibre-duplex"}, {"5", "D", "12", "fibre-duplex"}, {"4", "J", "0", ""}} {
		f := url.Values{"ajout": {"slots"}, "ajout_sc": {add.count}, "ajout_sn": {add.first}, "ajout_sp": {add.ports}, "ajout_sm": {add.medium}}
		for k, v := range posted {
			f[k] = v
		}
		if w := envoyer("POST", "/sites/1/equipment/1/slots", f, "marc"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/equipment/1#slots" {
			t.Fatalf("add %s: %d\n%s", add.first, w.Code, w.Body)
		}
		e, err := LireEquipement(context.Background(), d, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		posted = url.Values{"slots": {strconv.Itoa(len(e.Slots))}}
		for k, x := range e.Slots {
			n := strconv.Itoa(k)
			posted["sid_"+n], posted["sn_"+n], posted["sp_"+n], posted["sm_"+n], posted["sd_"+n] = []string{strconv.Itoa(x.ID)}, []string{x.Name}, []string{strconv.Itoa(x.Ports)}, []string{x.Medium}, []string{x.Destination}
		}
	}
	if n := compter(t, d, `SELECT ports FROM site_equipements WHERE id = 1`); n != 78 {
		t.Fatalf("%d ports", n)
	}
	posted.Set("sd_0", "Room 12")
	if w := envoyer("POST", "/sites/1/equipment/1/slots", posted, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	corps = envoyer("GET", "/sites/1/equipment/1", nil, "marc").Body.String()
	contient(t, "modular panel", corps, `name="sn_11" value="M"`, `name="sd_0" value="Room 12"`, `name="ajout_sn" value="N"`,
		`<td class="pnum">A-1</td>`, `<td class="pnum">D-07</td>`, `<tr class="groupe"><td colspan="4">A · 6 × Fibre duplex · Room 12</td></tr>`, `name="l_25"`)
	exclut(t, "modular panel", corps, `name="x_1"`, `name="s_1"`, `name="ajout_n"`, `<p class="muted">`)

	// The switch is patched to D-07 by its name, which its sheet shows.
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{"na_1": {"ODF-01"}, "pa_1": {"d-07"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("patch: %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE (equipement_id = 2 AND numero = 1 AND vers_equipement_id = 1 AND vers_port = 25) OR (equipement_id = 1 AND numero = 25 AND face = 'avant' AND vers_port = 1)`); n != 2 {
		t.Error("D-07 not patched")
	}
	contient(t, "switch", envoyer("GET", "/sites/1/equipment/2", nil, "marc").Body.String(), `name="pa_1" value="D-07"`)
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{"na_1": {"ODF-01"}, "pa_1": {"25"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("a modular panel's port by number: %d", w.Code)
	}

	// C removed: D-07 keeps its cable under its new number.
	posted.Set("sx_2", "1")
	if w := envoyer("POST", "/sites/1/equipment/1/slots", posted, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 2 AND numero = 1 AND vers_port = 19`); n != 1 {
		t.Error("D-07 lost its cable")
	}
	contient(t, "switch", envoyer("GET", "/sites/1/equipment/2", nil, "marc").Body.String(), `name="pa_1" value="D-07"`)

	// Refused: the sheet comes back with the message.
	posted.Del("sx_2")
	posted.Set("sn_1", "a")
	if w := envoyer("POST", "/sites/1/equipment/1/slots", posted, "marc"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `class="badge ko"`) {
		t.Errorf("duplicate name: %d", w.Code)
	}
	// Read only.
	lecture := envoyer("GET", "/sites/1/equipment/1", nil, "zoe").Body.String()
	exclut(t, "read only", lecture, `name="ajout_sn"`, "Enregistrer les emplacements", `name="sx_0"`)
	contient(t, "read only", lecture, `<td class="pnum">D-07</td>`)
	if w := envoyer("POST", "/sites/1/equipment/1/slots", posted, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("write without the right: %d", w.Code)
	}
}

// TestNextSlotName: series of slots follow letters or numbers.
func TestNextSlotName(t *testing.T) {
	for name, want := range map[string]string{"A": "B", "h": "i", "Z": "", "S1": "S2", "C09": "C10", "9": "10", "": "A", "-": ""} {
		if got := nextSlotName(name); got != want {
			t.Errorf("nextSlotName(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestSlotsExport: the patching sheet names a modular panel's ports, its
// own and those other devices are plugged into.
func TestSlotsExport(t *testing.T) {
	d, u, read, envoyer := slotBench(t)
	ctx := context.Background()
	if err := SaveSlots(ctx, d, u, 1, read(2), []Slot{{Name: "A", Ports: 6, Medium: "fibre-duplex"}, {Name: "D", Ports: 12, Medium: "fibre-duplex"}}); err != nil {
		t.Fatal(err)
	}
	link(t, d, u, read(1), 3, 2, 13)
	w := envoyer("GET", "/sites/1/export.xlsx", nil, "marc")
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	c := lireClasseur(t, w.Body.Bytes())
	if n := strings.Count(c, ">D-07<"); n != 2 {
		t.Errorf("D-07 written %d times", n)
	}
	if strings.Contains(c, ">13<") {
		t.Error("the port's number is written")
	}
}

// TestSlotsSheetRefused: a refused sheet comes back with the panel's
// ports still named by slot.
func TestSlotsSheetRefused(t *testing.T) {
	d, u, read, envoyer := slotBench(t)
	if err := SaveSlots(context.Background(), d, u, 1, read(2), []Slot{{Name: "A", Ports: 6, Medium: "fibre-duplex"}}); err != nil {
		t.Fatal(err)
	}
	w := envoyer("POST", "/sites/1/equipment/2", url.Values{"nom": {" "}, "type": {"panneau"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatal(w.Code)
	}
	contient(t, "refused sheet", w.Body.String(), `<td class="pnum">A-1</td>`, `name="sn_0" value="A"`)
}
