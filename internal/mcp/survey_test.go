package mcp

import (
	"net/http"
	"strings"
	"testing"
)

// TestNetworkAutomaticSurvey: the networks read show the nightly survey;
// update_network sets it with the tools right, alone or with the
// documentation's fields.
func TestNetworkAutomaticSurvey(t *testing.T) {
	d, h, _ := banc(t)
	// Léa may now run the tools, still without documenting.
	if _, err := d.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (50, 'outils.lancer', 1)`); err != nil {
		t.Fatal(err)
	}
	survey := map[string]any{"time": "02:15", "box_id": 1}
	if text := refused(t, h, cleNoe, "update_network", map[string]any{"site_id": 1, "network_id": 10, "automatic_survey": survey}); !strings.Contains(text, "outils.lancer") {
		t.Errorf("without the tools right: %q", text)
	}
	if text := refused(t, h, cleLea, "update_network", map[string]any{"site_id": 1, "network_id": 10, "note": "x", "automatic_survey": survey}); !strings.Contains(text, "site.documenter") {
		t.Errorf("fields without the right to document: %q", text)
	}
	if text := refused(t, h, cleLea, "update_network", map[string]any{"site_id": 1, "network_id": 10, "automatic_survey": map[string]any{"time": "02:15", "box_id": 2}}); !strings.Contains(text, "invalid input") {
		t.Errorf("box of another site: %q", text)
	}
	if text := refused(t, h, cleLea, "update_network", map[string]any{"site_id": 1, "network_id": 10, "automatic_survey": map[string]any{"time": "2h", "box_id": 1}}); !strings.Contains(text, "invalid input") {
		t.Errorf("time: %q", text)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE survey_time != ''`); n != 0 {
		t.Fatal("written after refusals")
	}
	text, isError := appeler(t, h, cleLea, "update_network", map[string]any{"site_id": 1, "network_id": 10, "automatic_survey": survey})
	if isError {
		t.Fatal(text)
	}
	contains(t, "update_network", text, `"automatic_survey":{"time":"02:15","box_id":1,"box":"Relais-01"}`)
	contains(t, "get_network", readTool(t, h, "get_network", map[string]any{"site_id": 1, "network_id": 10}), `"automatic_survey":{"time":"02:15","box_id":1,"box":"Relais-01"}`)
	list := readTool(t, h, "list_networks", map[string]any{"site_id": 1})
	contains(t, "list_networks", list, `"automatic_survey":{"time":"02:15","box_id":1,"box":"Relais-01"}`)
	if strings.Count(list, "automatic_survey") != 1 {
		t.Errorf("never shown: %s", list)
	}
	// Both together, by an account that has both rights; then "never".
	if _, err := d.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (51, 'outils.lancer', 1)`); err != nil {
		t.Fatal(err)
	}
	write(t, h, "update_network", map[string]any{"site_id": 1, "network_id": 11, "note": "PoE", "automatic_survey": map[string]any{"time": "04:00", "box_id": 3}})
	if n := entier(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE id = 11 AND note = 'PoE' AND survey_time = '04:00' AND survey_box_id = 3`); n != 1 {
		t.Error("fields and survey")
	}
	b := write(t, h, "update_network", map[string]any{"site_id": 1, "network_id": 11, "automatic_survey": map[string]any{"time": ""}})
	if strings.Contains(b, "automatic_survey") || entier(t, d, `SELECT COUNT(*) FROM site_reseaux WHERE id = 11 AND survey_time = '' AND survey_box_id IS NULL`) != 1 {
		t.Errorf("never: %s", b)
	}
}

// readTool calls a read tool as Léa and returns its text.
func readTool(t *testing.T, h http.Handler, name string, args map[string]any) string {
	t.Helper()
	text, isError := appeler(t, h, cleLea, name, args)
	if isError {
		t.Fatalf("%s: %q", name, text)
	}
	return text
}
