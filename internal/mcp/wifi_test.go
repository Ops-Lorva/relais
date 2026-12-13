package mcp

import (
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

// TestNoWifiPassword: a site's Wi-Fi password never comes out of a read
// tool, sealed or in clear, even for an account that can reveal it in
// the hub.
func TestNoWifiPassword(t *testing.T) {
	d, h, _ := banc(t)
	const password = "Wifi-Clinique-77"
	sealed, err := d.Cles.Sceller([]byte(password))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO site_wifi (site_id, ssid, reseau_id, securite, mdp, cree_le, modifie_le) VALUES (1, 'Clinique-Invites', 10, 'wpa2', ?, 1, 1)`, sealed); err != nil {
		t.Fatal(err)
	}
	forbidden := []string{password, base64.StdEncoding.EncodeToString(sealed), hex.EncodeToString(sealed)}
	called := 0
	for _, name := range nomsOutils {
		if !strings.HasPrefix(name, "list_") && !strings.HasPrefix(name, "get_") || slices.Contains(commandTools, name) {
			continue
		}
		args := map[string]any{"site_id": 1, "network_id": 10, "equipment_id": 21}
		for _, key := range []string{cleLea, cleAda} {
			w := poster(h, key, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}},
				map[string]string{"MCP-Protocol-Version": "2025-11-25"})
			called++
			for _, x := range forbidden {
				if strings.Contains(w.Body.String(), x) {
					t.Errorf("%s holds %q: %s", name, x, w.Body)
				}
			}
		}
	}
	if called < 10 {
		t.Errorf("%d calls only", called)
	}
}
