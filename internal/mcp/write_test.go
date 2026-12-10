package mcp

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/modeles"
)

// writeTools are the tools that write the documentation.
var writeTools = []string{"create_network", "update_network", "create_equipment", "update_equipment",
	"update_ports", "link_ports", "unlink_ports", "upload_file"}

// writeArgs returns valid arguments of write tool name on Cabinet Est
// (site 2), nil for a read tool.
func writeArgs(name string) map[string]any {
	switch name {
	case "create_network":
		return map[string]any{"name": "Voice Est"}
	case "update_network":
		return map[string]any{"network_id": 12, "note": "Upstairs"}
	case "create_equipment":
		return map[string]any{"name": "AP-EST", "type": "access_point"}
	case "update_equipment":
		return map[string]any{"equipment_id": 23, "note": "Closet"}
	case "update_ports":
		return map[string]any{"equipment_id": 23, "ports": []any{map[string]any{"number": 1, "label": "Uplink"}}}
	case "link_ports":
		return map[string]any{"equipment_id": 23, "port": 1, "to_text": "ISP box"}
	case "unlink_ports":
		return map[string]any{"equipment_id": 23, "port": 1}
	case "upload_file":
		return map[string]any{"name": "notes-est.txt", "content": "hello"}
	}
	return nil
}

// decode reads the JSON text of a tool result.
func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatalf("unreadable result: %q", text)
	}
	return m
}

// write calls a write tool that must succeed, as Noé, and returns its
// result as JSON text, keys sorted.
func write(t *testing.T, h http.Handler, name string, args map[string]any) string {
	t.Helper()
	text, isError := appeler(t, h, cleNoe, name, args)
	if isError {
		t.Fatalf("%s %v: error %q", name, args, text)
	}
	// Keys sorted, as the read tools' tests compare them.
	b, _ := json.Marshal(decode(t, text))
	return string(b)
}

// refused calls a tool that must fail and returns its message.
func refused(t *testing.T, h http.Handler, key, name string, args map[string]any) string {
	t.Helper()
	text, isError := appeler(t, h, key, name, args)
	if !isError {
		t.Fatalf("%s %v accepted: %s", name, args, text)
	}
	return text
}

func contains(t *testing.T, what, text string, wanted ...string) {
	t.Helper()
	for _, w := range wanted {
		if !strings.Contains(text, w) {
			t.Errorf("%s without %s: %s", what, w, text)
		}
	}
}

// TestWriteToolAnnotations: write tools are not read-only; only unlinking
// is destructive; creations and uploads are not idempotent. No tool
// deletes anything.
func TestWriteToolAnnotations(t *testing.T) {
	for _, o := range catalogue {
		if slices.Contains(commandTools, o.Name) {
			continue // TestCommandToolAnnotations
		}
		a := o.Annotations
		write := slices.Contains(writeTools, o.Name)
		if a["readOnlyHint"] != !write {
			t.Errorf("%s: readOnlyHint %v", o.Name, a["readOnlyHint"])
		}
		if a["destructiveHint"] != (o.Name == "unlink_ports") {
			t.Errorf("%s: destructiveHint %v", o.Name, a["destructiveHint"])
		}
		idempotent := !slices.Contains([]string{"create_network", "create_equipment", "upload_file"}, o.Name)
		if a["idempotentHint"] != idempotent {
			t.Errorf("%s: idempotentHint %v", o.Name, a["idempotentHint"])
		}
		for _, x := range []string{"delete", "remove", "retire", "purge"} {
			if strings.Contains(o.Name, x) {
				t.Errorf("deleting tool %s", o.Name)
			}
		}
	}
	for _, n := range writeTools {
		if outilsParNom[n] == nil {
			t.Errorf("missing tool %s", n)
		}
	}
}

// TestWriteToolsRequireRight: a key whose account lacks the page's right
// gets a tool error, and nothing is written.
func TestWriteToolsRequireRight(t *testing.T) {
	d, h, _ := banc(t)
	before := entier(t, d, `SELECT COUNT(*) FROM journal`)
	for _, n := range writeTools {
		args := writeArgs(n)
		args["site_id"] = 1
		switch n {
		case "update_network":
			args["network_id"] = 10
		case "update_equipment", "update_ports", "link_ports", "unlink_ports":
			args["equipment_id"] = 21
		}
		text := refused(t, h, cleLea, n, args)
		right := "site.documenter"
		if n == "upload_file" {
			right = "fichiers.site"
		}
		if !strings.Contains(text, "forbidden") || !strings.Contains(text, right) {
			t.Errorf("%s: %q", n, text)
		}
	}
	if after := entier(t, d, `SELECT COUNT(*) FROM journal`); after != before {
		t.Errorf("journal written without the right: %d -> %d", before, after)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE nom = 'Voice Est'`) + entier(t, d, `SELECT COUNT(*) FROM fichiers WHERE nom = 'notes-est.txt'`); n != 0 {
		t.Error("written without the right")
	}
}

// TestNetworkWrite: create and update a network with the page's
// validation; the result has the shape of get_network.
func TestNetworkWrite(t *testing.T) {
	d, h, _ := banc(t)
	m := decode(t, write(t, h, "create_network", map[string]any{"site_id": 1, "name": "Voice", "vlan": 30,
		"subnet": "10.30.0.5/24", "gateway": "10.30.0.1", "dhcp_start": "10.30.0.100", "dhcp_end": "10.30.0.150"}))
	b, _ := json.Marshal(m)
	contains(t, "create_network", string(b), `"name":"Voice"`, `"vlan":30`, `"subnet":"10.30.0.0/24"`, `"addresses":[`, `"state":"gateway"`)
	id := int64(m["id"].(float64))
	if n := entier(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE id = ? AND site_id = 1 AND vlan = 30`, id); n != 1 {
		t.Error("network not created")
	}

	if text := refused(t, h, cleNoe, "create_network", map[string]any{"site_id": 1, "name": "Bad", "vlan": 5000}); !strings.Contains(text, "VLAN: a number from 1 to 4094") {
		t.Errorf("invalid VLAN: %q", text)
	}
	if text := refused(t, h, cleNoe, "create_network", map[string]any{"site_id": 1, "vlan": 5}); !strings.Contains(text, "name") {
		t.Errorf("without a name: %q", text)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE nom = 'Bad'`); n != 0 {
		t.Error("invalid network created")
	}

	// Update: only the given fields change.
	b, _ = json.Marshal(decode(t, write(t, h, "update_network", map[string]any{"site_id": 1, "network_id": 11, "note": "PoE cameras"})))
	contains(t, "update_network", string(b), `"name":"Caméras"`, `"vlan":20`, `"subnet":"10.20.0.0/24"`, `"note":"PoE cameras"`)
	b, _ = json.Marshal(decode(t, write(t, h, "update_network", map[string]any{"site_id": 1, "network_id": 11, "vlan": 0, "gateway": ""})))
	if strings.Contains(string(b), `"vlan"`) || strings.Contains(string(b), `"gateway"`) || !strings.Contains(string(b), `"note":"PoE cameras"`) {
		t.Errorf("update_network clearing: %s", b)
	}
	if text := refused(t, h, cleNoe, "update_network", map[string]any{"site_id": 1, "network_id": 12, "note": "x"}); text != "network not found" {
		t.Errorf("network of another site: %q", text)
	}
	if text := refused(t, h, cleNoe, "update_network", map[string]any{"site_id": 1, "network_id": 11, "subnet": "nope"}); !strings.Contains(text, "Subnet") {
		t.Errorf("invalid subnet: %q", text)
	}

	// Journal: the MCP write, with tool and target, and the page's own entry.
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.mcp_tool_wrote' AND acteur_id = 4 AND detail LIKE '%update_network%' AND detail LIKE '%network 11%'`); n != 2 {
		t.Errorf("update_network journaled %d times", n)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_network_created' AND acteur_id = 4`); n != 1 {
		t.Error("network creation not journaled by the documentation")
	}
}

// TestEquipmentWrite: create and update equipment with the sheet's
// validation; a credential is attached by id and never revealed.
func TestEquipmentWrite(t *testing.T) {
	d, h, scelles := banc(t)
	text := write(t, h, "create_equipment", map[string]any{"site_id": 1, "name": "AP-01", "type": "access_point",
		"address": "192.168.10.30", "mac": "AA-BB-CC-00-00-30", "serial": "SN-7", "note": "Hall", "credential_id": 7})
	contains(t, "create_equipment", text, `"name":"AP-01"`, `"type":"access_point"`, `"address":"192.168.10.30"`, `"mac":"aa:bb:cc:00:00:30"`,
		`"credential":"Admin switchs"`, `"credential_id":7`, `"port_count":1`, `"serial":"SN-7"`)
	forbidden := []string{secretUtilisateur, secretMdp, "password", "username"}
	for _, s := range scelles {
		forbidden = append(forbidden, base64.StdEncoding.EncodeToString(s), hex.EncodeToString(s))
	}
	for _, x := range forbidden {
		if strings.Contains(text, x) {
			t.Errorf("credential value %q in %s", x, text)
		}
	}

	for args, wanted := range map[string]string{
		`{"site_id":1,"name":"X","type":"toaster"}`:                   "unknown type",
		`{"site_id":1,"type":"switch"}`:                               "name",
		`{"site_id":1,"name":"X","type":"switch","mac":"zz"}`:         "MAC address",
		`{"site_id":1,"name":"X","type":"switch","credential_id":99}`: "credential",
		`{"site_id":1,"name":"X","type":"switch","port_count":500}`:   "Ports",
	} {
		var a map[string]any
		json.Unmarshal([]byte(args), &a)
		if text := refused(t, h, cleNoe, "create_equipment", a); !strings.Contains(text, wanted) {
			t.Errorf("%s: %q", args, text)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM site_equipements WHERE nom = 'X'`); n != 0 {
		t.Error("invalid equipment created")
	}

	// Update: the given fields change, the others stay (credential, ports,
	// documented ports).
	text = write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": 21, "note": "Core", "name": "SW-CORE"})
	contains(t, "update_equipment", text, `"name":"SW-CORE"`, `"note":"Core"`, `"credential":"Admin switchs"`, `"port_count":24`, `"label":"Caméra hall"`, `"model":"S24"`)
	text = write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": 21, "credential_id": 0})
	if strings.Contains(text, "credential") {
		t.Errorf("credential not detached: %s", text)
	}
	if text := refused(t, h, cleNoe, "update_equipment", map[string]any{"site_id": 1, "equipment_id": 23, "note": "x"}); text != "equipment not found" {
		t.Errorf("equipment of another site: %q", text)
	}
	if text := refused(t, h, cleNoe, "update_equipment", map[string]any{"site_id": 1, "equipment_id": 21, "name": " "}); !strings.Contains(text, "name") {
		t.Errorf("empty name: %q", text)
	}

	// Rack: placed, moved, taken space refused, rack of another site
	// unknown, taken out.
	id := int64(decode(t, write(t, h, "create_equipment", map[string]any{"site_id": 1, "name": "SRV-01", "type": "server"}))["id"].(float64))
	text = write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "rack_id": 30, "position_u": 30, "height_u": 2})
	contains(t, "rack", text, `"rack":{"height_u":2,"id":30,"name":"Baie A","position_u":30}`)
	if text := refused(t, h, cleNoe, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "rack_id": 30, "position_u": 20}); !strings.Contains(text, "taken") {
		t.Errorf("taken space: %q", text)
	}
	if text := refused(t, h, cleNoe, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "rack_id": 31, "position_u": 1}); text != "rack not found" {
		t.Errorf("rack of another site: %q", text)
	}
	// Without rack_id, the position moves the equipment in its rack.
	text = write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "position_u": 33})
	contains(t, "move", text, `"rack":{"height_u":2,"id":30,"name":"Baie A","position_u":33}`)
	text = write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "rack_id": 0})
	if strings.Contains(text, `"rack"`) {
		t.Errorf("still in the rack: %s", text)
	}
	if text := refused(t, h, cleNoe, "update_equipment", map[string]any{"site_id": 1, "equipment_id": id, "position_u": 3}); !strings.Contains(text, "rack_id") {
		t.Errorf("position without rack: %q", text)
	}

	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.mcp_tool_wrote' AND detail LIKE '%update_equipment%equipment 21%'`); n != 2 {
		t.Errorf("update_equipment journaled %d times", n)
	}
}

// TestEquipmentModelKeepsPorts: choosing a catalogue model keeps the
// documented ports beyond those of the model, as the sheet does.
func TestEquipmentModelKeepsPorts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/device-types":
			w.Write([]byte(`{"tree":[{"path":"ACME","type":"tree"}]}`))
		case "/api/device-types/ACME":
			w.Write([]byte(`{"tree":[{"path":"S8.yaml","type":"blob"}]}`))
		case "/brut/device-types/ACME/S8.yaml":
			w.Write([]byte("manufacturer: ACME\nmodel: Switch 8\nslug: acme-s8\npart_number: S8-POE\nu_height: 1\ninterfaces:\n" +
				strings.Repeat("  - name: p\n    type: 1000base-t\n", 8)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	api, brut := modeles.API, modeles.Brut
	modeles.API, modeles.Brut = srv.URL+"/api/", srv.URL+"/brut/"
	defer func() { modeles.API, modeles.Brut = api, brut }()
	d, h, _ := banc(t)
	if err := modeles.RafraichirMarques(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if err := modeles.Suivre(t.Context(), d, "ACME"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO site_ports (equipement_id, numero, face, libelle) VALUES (21, 12, 'avant', 'Printer')`); err != nil {
		t.Fatal(err)
	}
	text := write(t, h, "update_equipment", map[string]any{"site_id": 1, "equipment_id": 21, "brand": "ACME", "model": "S8"})
	contains(t, "model change", text, `"brand":"ACME"`, `"model":"S8-POE"`, `"port_count":12`, `"label":"Printer"`, `"label":"Caméra hall"`,
		`"connected_to":{"equipment":"FW-01","equipment_id":20,"port":2}`)
}

// TestPortsWrite: a batch of ports of one equipment, with the semantics
// of the ports form; the other ports and links stay.
func TestPortsWrite(t *testing.T) {
	d, h, _ := banc(t)
	text := write(t, h, "update_ports", map[string]any{"site_id": 1, "equipment_id": 21, "ports": []any{
		map[string]any{"number": 3, "label": "Printer", "mode": "access", "native_network_id": 10, "connector": "rj45"},
		map[string]any{"number": 1, "tagged_network_ids": []any{}},
	}})
	contains(t, "update_ports", text, `{"connector":"rj45","label":"Printer","mode":"access","native_network":{"id":10,"name":"LAN","vlan":10},"number":3}`,
		`"label":"Uplink FW"`, `"connected_to":{"equipment":"FW-01","equipment_id":20,"port":2}`, `"label":"Caméra hall"`)
	if strings.Contains(text, `"tagged_networks"`) {
		t.Errorf("tags not cleared: %s", text)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 20 AND numero = 2 AND vers_equipement_id = 21 AND vers_port = 1`); n != 1 {
		t.Error("link of the other side lost")
	}
	text = write(t, h, "update_ports", map[string]any{"site_id": 1, "equipment_id": 21, "ports": []any{
		map[string]any{"number": 3, "mode": "trunk", "tagged_network_ids": []any{11, 10}}}})
	contains(t, "trunk", text, `"label":"Printer","mode":"trunk","native_network":{"id":10,"name":"LAN","vlan":10},"number":3,"tagged_networks":[{"id":11,"name":"Caméras","vlan":20}]`)

	for _, ports := range []any{
		[]any{map[string]any{"number": 99, "label": "x"}},
		[]any{map[string]any{"number": 2, "mode": "hybrid"}},
		[]any{map[string]any{"number": 2, "native_network_id": 12}},
		[]any{map[string]any{"number": 2, "label": "a"}, map[string]any{"number": 2, "label": "b"}},
		[]any{},
	} {
		refused(t, h, cleNoe, "update_ports", map[string]any{"site_id": 1, "equipment_id": 21, "ports": ports})
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 21 AND numero = 2 AND libelle != ''`); n != 0 {
		t.Error("refused batch partly written")
	}

	// Interfaces and primary address: the lines of the same list.
	text = write(t, h, "update_ports", map[string]any{"site_id": 1, "equipment_id": 22,
		"interfaces": []any{map[string]any{"name": "Vlan20", "address": "10.20.0.11"}}, "primary_address": "10.20.0.11"})
	contains(t, "interfaces", text, `"address":"10.20.0.11"`, `"interfaces":[{"address":"10.20.0.11","name":"Vlan20"}]`)
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.mcp_tool_wrote' AND detail LIKE '%update_ports%equipment 21%'`); n != 2 {
		t.Errorf("update_ports journaled %d times", n)
	}
}

// TestLinkWrite: link and unlink ports, on both ends, front and rear of a
// patch panel, and free text.
func TestLinkWrite(t *testing.T) {
	d, h, _ := banc(t)
	if _, err := d.DB.Exec(`INSERT INTO site_equipements (id, site_id, nom, type, ports, cree_le, modifie_le) VALUES (24, 1, 'PP-01', 'panneau', 24, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	text := write(t, h, "link_ports", map[string]any{"site_id": 1, "equipment_id": 20, "port": 3, "to_equipment_id": 21, "to_port": 8})
	contains(t, "link_ports", text, `"connected_to":{"equipment":"SW-01","equipment_id":21,"port":8}`, `"connected_to":{"text":"Internet"}`)
	if n := entier(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 21 AND numero = 8 AND vers_equipement_id = 20 AND vers_port = 3`); n != 1 {
		t.Error("other end not linked")
	}
	text = write(t, h, "link_ports", map[string]any{"site_id": 1, "equipment_id": 24, "port": 1, "side": "rear", "to_equipment_id": 21, "to_port": 9})
	contains(t, "rear", text, `"rear_connected_to":{"equipment":"SW-01","equipment_id":21,"port":9}`)
	text = write(t, h, "link_ports", map[string]any{"site_id": 1, "equipment_id": 21, "port": 10, "to_equipment_id": 24, "to_port": 2, "to_side": "front"})
	contains(t, "to front", text, `"connected_to":{"equipment":"PP-01","equipment_id":24,"port":2}`)
	text = write(t, h, "link_ports", map[string]any{"site_id": 1, "equipment_id": 21, "port": 11, "to_text": "Printer room"})
	contains(t, "text", text, `"connected_to":{"text":"Printer room"}`)

	for _, args := range []map[string]any{
		{"port": 3, "to_equipment_id": 21, "to_port": 99},
		{"port": 3, "to_equipment_id": 23, "to_port": 1},
		{"port": 3, "side": "rear", "to_text": "x"},
		{"port": 3, "to_equipment_id": 21, "to_port": 8, "to_text": "x"},
		{"port": 3},
		{"port": 50, "to_text": "x"},
	} {
		args["site_id"], args["equipment_id"] = 1, 20
		refused(t, h, cleNoe, "link_ports", args)
	}

	text = write(t, h, "unlink_ports", map[string]any{"site_id": 1, "equipment_id": 20, "port": 2})
	if strings.Contains(text, `"equipment":"SW-01","equipment_id":21,"port":1`) {
		t.Errorf("still linked: %s", text)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM site_ports WHERE (equipement_id = 21 AND numero = 1 OR equipement_id = 20 AND numero = 2) AND vers_equipement_id IS NOT NULL`); n != 0 {
		t.Error("an end is still linked")
	}
	text = write(t, h, "unlink_ports", map[string]any{"site_id": 1, "equipment_id": 24, "port": 1, "side": "rear"})
	if strings.Contains(text, "rear_connected_to") {
		t.Errorf("rear still linked: %s", text)
	}
	text = write(t, h, "unlink_ports", map[string]any{"site_id": 1, "equipment_id": 20, "port": 1})
	if strings.Contains(text, "Internet") {
		t.Errorf("free text still there: %s", text)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.mcp_tool_wrote' AND detail LIKE '%unlink_ports%equipment 20 port 2%'`); n != 1 {
		t.Error("unlink_ports not journaled")
	}
}

// TestUploadFile: text or base64 content, into the site's root or its
// plans folder; the sensitive configurations folder needs an elevation
// that a key cannot give. The content never goes to the journal.
func TestUploadFile(t *testing.T) {
	d, h, _ := banc(t)
	m := decode(t, write(t, h, "upload_file", map[string]any{"site_id": 1, "name": "notes.txt", "content": "TOPSECRETCONTENT"}))
	if m["name"] != "notes.txt" || m["size"] != float64(16) || m["folder"] != nil || m["id"] == nil {
		t.Errorf("upload_file: %v", m)
	}
	m = decode(t, write(t, h, "upload_file", map[string]any{"site_id": 1, "name": "plan.bin", "folder": "plans", "content_base64": base64.StdEncoding.EncodeToString([]byte{0, 1, 2})}))
	if m["size"] != float64(3) || m["folder"] != "Documentation" {
		t.Errorf("upload_file plans: %v", m)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE f.nom = 'plan.bin' AND o.nom = 'Plans' AND o.site_id = 1`); n != 1 {
		t.Error("not in the plans folder")
	}
	if text := refused(t, h, cleNoe, "upload_file", map[string]any{"site_id": 1, "name": "run.cfg", "folder": "configs", "content": "x"}); !strings.Contains(text, "elevation") {
		t.Errorf("configs: %q", text)
	}
	if text := refused(t, h, cleNoe, "upload_file", map[string]any{"site_id": 1, "name": "notes.txt", "content": "again"}); !strings.Contains(text, "already exists") {
		t.Errorf("duplicate: %q", text)
	}
	for _, args := range []map[string]any{
		{"name": "a.txt"},
		{"name": "a.txt", "content": "x", "content_base64": "eA=="},
		{"name": "a.txt", "content_base64": "%%%"},
		{"name": "", "content": "x"},
		{"name": "a.txt", "content": "x", "folder": "elsewhere"},
		{"name": "big.txt", "content": strings.Repeat("x", maxFileSize+1)},
	} {
		args["site_id"] = 1
		refused(t, h, cleNoe, "upload_file", args)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM fichiers WHERE nom IN ('run.cfg', 'a.txt', 'big.txt')`); n != 0 {
		t.Error("refused file stored")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, 'TOPSECRETCONTENT') > 0`); n != 0 {
		t.Error("file content in the journal")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.mcp_tool_wrote' AND detail LIKE '%upload_file%notes.txt%'`); n != 1 {
		t.Error("upload_file not journaled")
	}
}
