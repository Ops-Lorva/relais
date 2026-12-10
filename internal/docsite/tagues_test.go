package docsite

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A port carries its network (native) and tagged networks: ticked on the
// sheet, kept without the native one or a network of another site.
func TestReseauxTaguesDuPort(t *testing.T) {
	d, envoyer := hub(t)
	for _, f := range []url.Values{{"nom": {"Lan"}, "vlan": {"1"}}, {"nom": {"Mgmt"}, "vlan": {"100"}}, {"nom": {"Cam"}, "vlan": {"108"}}} {
		if w := envoyer("POST", "/sites/1/networks/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("réseau : %d %s", w.Code, w.Body)
		}
	}
	var ids []string
	rows, _ := d.DB.Query(`SELECT id FROM site_reseaux WHERE site_id = 1 AND nom IN ('Lan', 'Mgmt', 'Cam') ORDER BY vlan`)
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) != 3 {
		t.Fatal(ids)
	}
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"SW-T"}, "type": {"switch"}, "ports": {"2"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	var eq string
	d.DB.QueryRow(`SELECT id FROM site_equipements WHERE nom = 'SW-T'`).Scan(&eq)
	// Port 1: native Lan, tagged Mgmt and Cam (Lan ticked too: ignored).
	if w := envoyer("POST", "/sites/1/equipment/"+eq+"/ports", url.Values{"r_1": {ids[0]}, "t_1": {ids[1], ids[2], ids[0]}, "m_1": {"trunk"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("ports : %d %s", w.Code, w.Body)
	}
	var tagues string
	d.DB.QueryRow(`SELECT reseaux_tagues FROM site_ports WHERE equipement_id = ? AND numero = 1`, eq).Scan(&tagues)
	if tagues != ids[1]+","+ids[2] {
		t.Errorf("tagués : %q", tagues)
	}
	c := envoyer("GET", "/sites/1/equipment/"+eq, nil, "marc").Body.String()
	for _, m := range []string{`name="t_1" value="` + ids[1] + `" checked`, `name="t_1" value="` + ids[2] + `" checked`, `<span class="mono">100</span><span class="mono">108</span>`, `name="t_2" value="` + ids[1] + `">`} {
		if !strings.Contains(c, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if strings.Contains(c, `name="t_1" value="`+ids[0]+`" checked`) {
		t.Error("natif gardé parmi les tagués")
	}
	// An unknown network is refused.
	if w := envoyer("POST", "/sites/1/equipment/"+eq+"/ports", url.Values{"t_1": {"9999"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("réseau inconnu : %d", w.Code)
	}
}
