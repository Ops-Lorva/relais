package docsite

import "testing"

// A network's MAC column shows the sheet's MAC, seen or not by the
// survey; another MAC read at the same address is flagged next to it.
func TestMACDeLaFiche(t *testing.T) {
	r := Reseau{SousReseau: "192.0.2.0/24"}
	eq := []Equipement{
		{ID: 1, Nom: "SW-01", Adresse: "192.0.2.10", MAC: "aa:bb:cc:00:00:01"},
		{ID: 2, Nom: "SW-02", Adresse: "192.0.2.11", MAC: "aa:bb:cc:00:00:02"},
		{ID: 3, Nom: "SW-03", Adresse: "192.0.2.12"},
	}
	vus := []Hote{
		{IP: "192.0.2.11", MAC: "AA:BB:CC:00:00:99"},
		{IP: "192.0.2.12", MAC: "AA:BB:CC:00:00:03"},
	}
	o := Occuper(r, eq, nil, vus)
	par := map[string]Adresse{}
	for _, a := range o.Connues {
		par[a.Adresse] = a
	}
	if a := par["192.0.2.10"]; a.Vue || a.MACAffichee() != "AA:BB:CC:00:00:01" || a.MACAutre() {
		t.Errorf("fiche non vue : %+v", a)
	}
	if a := par["192.0.2.11"]; !a.Vue || a.MACAffichee() != "AA:BB:CC:00:00:02" || !a.MACAutre() || a.MAC != "AA:BB:CC:00:00:99" {
		t.Errorf("autre MAC lue : %+v", a)
	}
	if a := par["192.0.2.12"]; a.MACAffichee() != "AA:BB:CC:00:00:03" || a.MACAutre() {
		t.Errorf("fiche sans MAC : %+v", a)
	}
}
