package docsite

import (
	"net/http"
	"net/url"
	"reflect"
	"testing"
)

// TestNATOutsideChoices: the outside end of a rule is chosen among the
// firewall's own lines (interfaces, then ports' addresses); a value no
// longer documented stays offered, selected, first.
func TestNATOutsideChoices(t *testing.T) {
	fw := Equipement{Nom: "FW-01", Type: "pare-feu", Adresse: "10.20.0.1",
		Interfaces:    []Interface{{Nom: "WAN", Adresse: "203.0.113.10"}, {Nom: "WAN2"}, {Nom: "LAN", Adresse: "10.20.0.1"}, {Adresse: "203.0.113.11"}},
		AdressesPorts: []Interface{{Port: 3, Adresse: "198.51.100.2"}}}
	all := []natChoice{{"203.0.113.10", "WAN — 203.0.113.10", false}, {"WAN2", "WAN2", false}, {"10.20.0.1", "LAN — 10.20.0.1", false},
		{"203.0.113.11", "203.0.113.11", false}, {"198.51.100.2", "198.51.100.2", false}}
	sel := func(k int, value string) []natChoice {
		l := append([]natChoice(nil), all...)
		l[k].Value, l[k].Selected = value, true
		return l
	}
	for current, want := range map[string][]natChoice{
		"":             all,
		"203.0.113.10": sel(0, "203.0.113.10"),
		// A rule written with the interface's name keeps it: saved back unchanged.
		"WAN":          sel(0, "WAN"),
		"WAN2":         sel(1, "WAN2"),
		"198.51.100.2": sel(4, "198.51.100.2"),
		"192.0.2.99":   append([]natChoice{{"192.0.2.99", "192.0.2.99", true}}, all...),
	} {
		if got := fw.OutsideChoices(current); !reflect.DeepEqual(got, want) {
			t.Errorf("%q :\n%v\nwant\n%v", current, got, want)
		}
	}
	// Nothing documented: no list, the field stays free.
	if got := (Equipement{Type: "pare-feu"}).OutsideChoices("WAN"); got != nil {
		t.Errorf("empty firewall: %v", got)
	}
	for in, want := range map[string]string{"WAN": "203.0.113.10", "wan": "203.0.113.10", "WAN2": "WAN2", "203.0.113.11": "203.0.113.11", "OPT1": "OPT1"} {
		if got := fw.PublicAddress(in); got != want {
			t.Errorf("PublicAddress(%q) = %q, want %q", in, got, want)
		}
	}
}

// natFirewall documents site 1 with a firewall (1) carrying a WAN with an
// address, a WAN2 without one and a LAN, and a camera (2).
func natFirewall(t *testing.T) (func(methode, chemin string, f url.Values, qui string) string, func(q string, args ...any) int, func(chemin string, f url.Values, qui string, code int) string, func(q string)) {
	t.Helper()
	d, envoyer := hub(t)
	for _, f := range []url.Values{
		{"fenetre": {"1"}, "nom": {"FW-01"}, "type": {"pare-feu"}, "if_nom": {"WAN", "WAN2", "LAN"}, "if_adresse": {"203.0.113.10", "", "10.20.0.1"}},
		{"fenetre": {"1"}, "nom": {"cam-0001"}, "type": {"camera"}, "adresse": {"10.20.0.21"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("%s : %d", f.Get("nom"), w.Code)
		}
	}
	lire := func(methode, chemin string, f url.Values, qui string) string {
		t.Helper()
		return envoyer(methode, chemin, f, qui).Body.String()
	}
	poster := func(chemin string, f url.Values, qui string, code int) string {
		t.Helper()
		w := envoyer("POST", chemin, f, qui)
		if w.Code != code {
			t.Fatalf("%s %v : %d\n%s", chemin, f, w.Code, w.Body)
		}
		return w.Header().Get("Location") + w.Body.String()
	}
	exec := func(q string) {
		t.Helper()
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return lire, func(q string, args ...any) int { return compter(t, d, q, args...) }, poster, exec
}

// TestNATOutsideSelect: the form offers the firewall's lines; the server
// takes only one of them, or the value the rule already had.
func TestNATOutsideSelect(t *testing.T) {
	lire, compter, poster, exec := natFirewall(t)
	base := "/sites/1/equipment/1/nat"
	contient(t, "nouvelle", lire("GET", "/sites/1/equipment/1?vue=rules&rule=new", nil, "marc"),
		`<select class="sel mono" name="outside"><option value=""></option><option value="203.0.113.10">WAN — 203.0.113.10</option><option value="WAN2">WAN2</option><option value="10.20.0.1">LAN — 10.20.0.1</option></select>`)
	rule := func(outside string) url.Values {
		return url.Values{"name": {"R"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {outside}, "external_port": {"443"}, "internal_address": {"10.20.0.21"}, "enabled": {"1"}}
	}
	poster(base+"/new", rule("203.0.113.10"), "marc", http.StatusSeeOther)
	poster(base+"/new", rule("WAN2"), "marc", http.StatusSeeOther)
	poster(base+"/new", rule("WAN"), "marc", http.StatusSeeOther)
	// Not documented on the firewall: refused, said in the window.
	corps := poster(base+"/new", rule("198.51.100.66"), "marc", http.StatusBadRequest)
	contient(t, "refus", corps, `<dialog class="dlg" id="nat-0" data-fenetre open>`, `absente de la fiche`)
	poster(base+"/new", rule("OPT1"), "marc", http.StatusBadRequest)
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules`); n != 3 {
		t.Fatalf("%d rules", n)
	}

	// A rule whose value is no longer documented: shown selected, kept on save,
	// but not changed into another undocumented value.
	exec(`UPDATE site_nat_rules SET outside = '192.0.2.99' WHERE id = 1`)
	contient(t, "orpheline", lire("GET", "/sites/1/equipment/1?vue=rules&rule=1", nil, "marc"),
		`<select class="sel mono" name="outside"><option value=""></option><option value="192.0.2.99" selected>192.0.2.99</option><option value="203.0.113.10">`)
	f := rule("192.0.2.99")
	f.Set("name", "R2")
	poster(base+"/1", f, "marc", http.StatusSeeOther)
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules WHERE id = 1 AND name = 'R2' AND outside = '192.0.2.99'`); n != 1 {
		t.Error("orphan value lost")
	}
	poster(base+"/1", rule("192.0.2.98"), "marc", http.StatusBadRequest)
	poster(base+"/2", rule("192.0.2.99"), "marc", http.StatusBadRequest) // another rule's orphan
	// The interface's name stays selected as written.
	contient(t, "nom", lire("GET", "/sites/1/equipment/1?vue=rules&rule=3", nil, "marc"), `<option value="WAN" selected>WAN — 203.0.113.10</option>`)

	// Read-only: no form, the right is unchanged.
	poster(base+"/new", rule("203.0.113.10"), "zoe", http.StatusForbidden)
	exclut(t, "lecture", lire("GET", "/sites/1/equipment/1?vue=rules", nil, "zoe"), `name="outside"`)

	// A firewall without any documented line keeps a free field.
	poster("/sites/1/equipment/new", url.Values{"fenetre": {"1"}, "nom": {"FW-02"}, "type": {"pare-feu"}}, "marc", http.StatusSeeOther)
	contient(t, "vide", lire("GET", "/sites/1/equipment/3?vue=rules&rule=new", nil, "marc"), `<input class="in mono" type="text" name="outside" value="" placeholder="WAN"`)
	poster("/sites/1/equipment/3/nat/new", rule("WAN"), "marc", http.StatusSeeOther)
}

// TestNATExposedLine: the exposed device's sheet gives one line per rule,
// "Exposed by <firewall> : <public address>:<port> (<protocol>)", the
// interface's address in place of its name.
func TestNATExposedLine(t *testing.T) {
	lire, _, poster, _ := natFirewall(t)
	base := "/sites/1/equipment/1/nat"
	poster(base+"/new", url.Values{"name": {"Caméra"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"8443"},
		"internal_address": {"10.20.0.21"}, "internal_port": {"443"}, "allowed_source": {"198.51.100.7"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	poster(base+"/new", url.Values{"name": {"Plage"}, "kind": {"port-forward"}, "protocol": {"tcp-udp"}, "outside": {"203.0.113.10"}, "external_port": {"8000-8010"},
		"internal_address": {"10.20.0.21"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	poster(base+"/new", url.Values{"name": {"Secours"}, "kind": {"port-forward"}, "protocol": {"udp"}, "outside": {"WAN2"}, "external_port": {"80"},
		"internal_address": {"10.20.0.21"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	poster(base+"/new", url.Values{"name": {"Totale"}, "kind": {"one-to-one"}, "outside": {"203.0.113.10"}, "internal_address": {"10.20.0.21"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	cam := lire("GET", "/sites/1/equipment/2", nil, "zoe")
	by := `<div>Exposé par <a href="/sites/1/equipment/1?vue=rules#rules">FW-01</a> : `
	contient(t, "caméra", cam,
		by+`<span class="mono">203.0.113.10:8443</span> (TCP)</div>`,
		by+`<span class="mono">203.0.113.10:8000-8010</span> (TCP&#43;UDP)</div>`,
		by+`<span class="mono">WAN2:80</span> (UDP)</div>`,
		by+`<span class="mono">203.0.113.10</span> (NAT 1:1)</div>`)
	// The internal port and the allowed source stay on the firewall's sheet.
	exclut(t, "caméra", cam, `> sur <`, `:443`, `198.51.100.7`)
}

// TestNATInsideName: in the rules list, the inside end is followed by the
// name of the site's device holding the address, a link to its sheet; the
// address alone when none does.
func TestNATInsideName(t *testing.T) {
	lire, _, poster, _ := natFirewall(t)
	base := "/sites/1/equipment/1/nat"
	pf := func(name, inside string) url.Values {
		return url.Values{"name": {name}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"8443"},
			"internal_address": {inside}, "internal_port": {"443"}, "enabled": {"1"}}
	}
	poster(base+"/new", pf("Connue", "10.20.0.21"), "marc", http.StatusSeeOther)
	poster(base+"/new", pf("Inconnue", "10.20.0.99"), "marc", http.StatusSeeOther)
	poster(base+"/new", url.Values{"name": {"Totale"}, "kind": {"one-to-one"}, "outside": {"203.0.113.10"}, "internal_address": {"10.20.0.21"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	regles := lire("GET", "/sites/1/equipment/1?vue=rules", nil, "zoe")
	contient(t, "règles", regles,
		`<span class="mono">10.20.0.21:443</span> (<a href="/sites/1/equipment/2">cam-0001</a>)</td>`,
		`<span class="mono">10.20.0.99:443</span></td>`,
		`<span class="mono">10.20.0.21</span> (<a href="/sites/1/equipment/2">cam-0001</a>)</td>`)

	// Two devices on the same address: the first by name, as for Exposures.
	poster("/sites/1/equipment/new", url.Values{"fenetre": {"1"}, "nom": {"AAA-cam"}, "type": {"camera"}, "adresse": {"10.20.0.21"}}, "marc", http.StatusSeeOther)
	regles = lire("GET", "/sites/1/equipment/1?vue=rules", nil, "zoe")
	contient(t, "doublon", regles, `<span class="mono">10.20.0.21:443</span> (<a href="/sites/1/equipment/3">AAA-cam</a>)</td>`)
	exclut(t, "doublon", regles, `>cam-0001</a>`)
	contient(t, "doublon", lire("GET", "/sites/1/equipment/3", nil, "zoe"), `Exposé par`)
	exclut(t, "doublon", lire("GET", "/sites/1/equipment/2", nil, "zoe"), `Exposé par`)

	// Retired: the next device holding the address, then the address alone.
	poster("/sites/1/equipment/3/retire", nil, "marc", http.StatusSeeOther)
	contient(t, "retrait", lire("GET", "/sites/1/equipment/1?vue=rules", nil, "zoe"), `<span class="mono">10.20.0.21:443</span> (<a href="/sites/1/equipment/2">cam-0001</a>)</td>`)
	poster("/sites/1/equipment/2/retire", nil, "marc", http.StatusSeeOther)
	regles = lire("GET", "/sites/1/equipment/1?vue=rules", nil, "zoe")
	contient(t, "retrait", regles, `<span class="mono">10.20.0.21:443</span></td>`)
	exclut(t, "retrait", regles, `href="/sites/1/equipment/2"`, `href="/sites/1/equipment/3"`)
}
