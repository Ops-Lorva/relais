package mcp

import (
	"strconv"
	"strings"
	"testing"
)

// TestSlotsWrite: a model gives a patch panel its slots and cassettes,
// renames and resizes them, and reads, documents and patches the ports
// by their "<slot>-<n>" name.
func TestSlotsWrite(t *testing.T) {
	d, h, _ := banc(t)
	text := write(t, h, "create_equipment", map[string]any{"site_id": 1, "name": "ODF-01", "type": "patch_panel", "slots": []any{
		map[string]any{"name": "A", "port_count": 6, "medium": "fibre-duplex", "destination": "Room 12"},
		map[string]any{"name": "B", "port_count": 12, "medium": "fibre-duplex"},
		map[string]any{"name": "J"},
	}})
	contains(t, "create_equipment", text, `"port_count":18`,
		`"slots":[{"destination":"Room 12","first_port":1,"medium":"fibre-duplex","name":"A","port_count":6},{"first_port":7,"medium":"fibre-duplex","name":"B","port_count":12},{"name":"J"}]`)
	id := entier(t, d, `SELECT id FROM site_equipements WHERE nom = 'ODF-01'`)

	// Documented and patched by name.
	text = write(t, h, "update_ports", map[string]any{"site_id": 1, "equipment_id": id, "ports": []any{map[string]any{"name": "b-07", "label": "Spare"}}})
	contains(t, "update_ports", text, `"label":"Spare","medium":"fibre-duplex","name":"B-07","number":13`)
	text = write(t, h, "link_ports", map[string]any{"site_id": 1, "equipment_id": 21, "port": 12, "to_equipment_id": id, "to_port_name": "B-07"})
	contains(t, "link_ports", text, `"connected_to":{"equipment":"ODF-01","equipment_id":`+strconv.FormatInt(id, 10)+`,"port":13,"port_name":"B-07"}`)
	text = write(t, h, "link_ports", map[string]any{"site_id": 1, "equipment_id": id, "port_name": "A-1", "side": "rear", "to_text": "Room 12 ODF"})
	contains(t, "link_ports by name", text, `"name":"A-1","number":1,"rear_connected_to":{"text":"Room 12 ODF"}`)

	// Renamed and shrunk: B (now D) keeps its cable under its new number.
	text = write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "slots": []any{
		map[string]any{"name": "A", "port_count": 4, "medium": "fibre-duplex"},
		map[string]any{"name": "D", "previous_name": "B", "port_count": 12, "medium": "fibre-duplex"},
	}})
	contains(t, "rename", text, `"port_count":16`, `"name":"D-07","number":11`)
	if n := entier(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 21 AND numero = 12 AND vers_port = 11`); n != 1 {
		t.Error("D-07 lost its cable")
	}
	text = write(t, h, "unlink_ports", map[string]any{"site_id": 1, "equipment_id": id, "port_name": "D-07"})
	contains(t, "unlink_ports", text, `"name":"D-07","number":11}`)
	if n := entier(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 21 AND numero = 12 AND vers_equipement_id IS NOT NULL`); n != 0 {
		t.Error("the switch is still linked")
	}

	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"update_ports", map[string]any{"equipment_id": id, "ports": []any{map[string]any{"name": "Z-1", "label": "x"}}}},
		{"update_ports", map[string]any{"equipment_id": id, "ports": []any{map[string]any{"number": 1, "name": "A-1", "label": "x"}}}},
		{"link_ports", map[string]any{"equipment_id": 21, "port": 12, "to_equipment_id": id, "to_port": 11, "to_port_name": "D-07"}},
		{"link_ports", map[string]any{"equipment_id": 21, "port": 12, "to_equipment_id": id, "to_port_name": "D-13"}},
		{"update_equipment", map[string]any{"equipment_id": id, "port_count": 20}},
		{"update_equipment", map[string]any{"equipment_id": id, "slots": []any{map[string]any{"name": "E", "previous_name": "Q"}}}},
		{"update_equipment", map[string]any{"equipment_id": 21, "slots": []any{map[string]any{"name": "A", "port_count": 6}}}},
		{"update_equipment", map[string]any{"equipment_id": id, "slots": []any{map[string]any{"name": "A"}, map[string]any{"name": "a"}}}},
	} {
		c.args["site_id"] = 1
		refused(t, h, cleNoe, c.tool, c.args)
	}
	// Flat again.
	text = write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "slots": []any{}})
	contains(t, "flat", text, `"port_count":0`)
	if strings.Contains(text, `"slots"`) {
		t.Errorf("slots left: %s", text)
	}
}
