package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestNATRulesRead: get_equipment returns a firewall's NAT rules, the
// device each one leads to, and on that device the rules exposing it, with
// where it is reached from outside (the WAN's address).
func TestNATRulesRead(t *testing.T) {
	d, h, _ := banc(t)
	if _, err := d.DB.Exec(`INSERT INTO site_nat_rules (id, equipment_id, name, kind, protocol, outside, external_port, internal_address, internal_port, allowed_source, enabled, created_at, updated_at, retired_at) VALUES
		(1, 20, 'Camera hall', 'port-forward', 'tcp', 'WAN', '8443', '10.20.0.10', '443', '198.51.100.7', 1, 1, 1, NULL),
		(2, 20, 'Old', 'port-forward', 'tcp', 'WAN', '80', '10.20.0.10', '', '', 1, 1, 1, 5)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE site_equipements SET interfaces = '[{"nom":"WAN","adresse":"203.0.113.10"}]' WHERE id = 20`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO site_nat_rules (id, equipment_id, name, kind, protocol, outside, source_network, enabled, created_at, updated_at) VALUES
		(3, 20, 'LAN out', 'outbound', 'any', 'WAN', '192.168.10.0/24', 0, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(donnees(t, h, cleLea, "get_equipment", map[string]any{"site_id": 1, "equipment_id": 20}))
	contains(t, "firewall", string(b),
		`"nat_rules":[{"allowed_source":"198.51.100.7","enabled":true,"external_port":"8443","id":1,"internal_address":"10.20.0.10","internal_equipment":"CAM-01","internal_equipment_id":22,"internal_port":"443","kind":"port-forward","name":"Camera hall","outside":"WAN","protocol":"tcp"},`,
		`{"enabled":false,"id":3,"kind":"outbound","name":"LAN out","outside":"WAN","protocol":"any","source_network":"192.168.10.0/24"}]`)
	if strings.Contains(string(b), `"Old"`) {
		t.Errorf("removed rule returned: %s", b)
	}
	b, _ = json.Marshal(donnees(t, h, cleLea, "get_equipment", map[string]any{"site_id": 1, "equipment_id": 22}))
	contains(t, "camera", string(b), `"exposed_by":[{"equipment":"FW-01","equipment_id":20,"exposed":"TCP/8443","public":"203.0.113.10:8443","rule":"Camera hall","rule_id":1}]`)
	b, _ = json.Marshal(donnees(t, h, cleLea, "get_equipment", map[string]any{"site_id": 1, "equipment_id": 21}))
	if strings.Contains(string(b), "nat_rules") || strings.Contains(string(b), "exposed_by") {
		t.Errorf("switch: %s", b)
	}
}
