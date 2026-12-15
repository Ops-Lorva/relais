package docsite

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
)

// natBench documents site 1 with a firewall (1) whose WAN is 203.0.113.10,
// a camera (2), a server (3) and a switch (4).
func natBench(t *testing.T) (func(methode, chemin string, f url.Values, qui string) string, func(q string, args ...any) int, func(chemin string, f url.Values, qui string, code int) string) {
	t.Helper()
	d, envoyer := hub(t)
	for _, f := range []url.Values{
		{"fenetre": {"1"}, "nom": {"FW-01"}, "type": {"pare-feu"}, "adresse": {"10.20.0.1"}, "ports": {"4"},
			"if_nom": {"WAN", "LAN"}, "if_adresse": {"203.0.113.10", "10.20.0.1"}},
		{"fenetre": {"1"}, "nom": {"cam-0001"}, "type": {"camera"}, "adresse": {"10.20.0.21"}},
		{"fenetre": {"1"}, "nom": {"SRV-01"}, "type": {"serveur"}, "adresse": {"10.20.0.10"}},
		{"fenetre": {"1"}, "nom": {"SW-01"}, "type": {"switch"}, "adresse": {"10.20.0.2"}, "ports": {"8"}},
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
	return lire, func(q string, args ...any) int { return compter(t, d, q, args...) }, poster
}

// TestNATTabs: a router's or firewall's sheet switches between its ports
// and its rules, one at a time, the tab kept in the URL; any other sheet
// stays without tabs.
func TestNATTabs(t *testing.T) {
	lire, _, _ := natBench(t)
	ports := lire("GET", "/sites/1/equipment/1", nil, "marc")
	contient(t, "onglet ports", ports, `<nav class="seg" aria-label="FW-01">`,
		`<a href="/sites/1/equipment/1#ports" aria-current="page">Ports</a>`, `<a href="/sites/1/equipment/1?vue=rules#rules">Règles</a>`,
		`id="ports"`, `name="l_1"`)
	exclut(t, "onglet ports", ports, `id="rules"`)
	regles := lire("GET", "/sites/1/equipment/1?vue=rules", nil, "marc")
	contient(t, "onglet règles", regles, `<a href="/sites/1/equipment/1?vue=rules#rules" aria-current="page">Règles</a>`, `id="rules"`,
		`data-ouvre="nat-0"`, `<div class="empty">Aucune règle</div>`)
	exclut(t, "onglet règles", regles, `id="ports"`, `name="l_1"`)
	// Neither tabs nor rules elsewhere, even asked for.
	sw := lire("GET", "/sites/1/equipment/4?vue=rules", nil, "marc")
	contient(t, "switch", sw, `<section class="pan plein" id="ports"><header><h2>Ports et interfaces</h2>`)
	exclut(t, "switch", sw, `<nav class="seg"`, `id="rules"`, "Règles")
}

// TestNATRules: one rule of each type, the fields of its type only,
// checked and normalized; the inside address leads to the device holding
// it, whose sheet says it is exposed; edit, removal, rights.
func TestNATRules(t *testing.T) {
	lire, compter, poster := natBench(t)
	base := "/sites/1/equipment/1/nat"
	loc := poster(base+"/new", url.Values{"name": {"Caméra hall"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"},
		"external_port": {" 8443 "}, "internal_address": {"10.20.0.21"}, "internal_port": {"443"}, "allowed_source": {"198.51.100.7, 203.0.113.0/24"},
		"source_network": {"10.9.9.0/24"}, "translated_address": {"192.0.2.9"}, "enabled": {"1"}, "note": {"Accès mainteneur"}}, "marc", http.StatusSeeOther)
	if !strings.HasPrefix(loc, "/sites/1/equipment/1?vue=rules#rules") {
		t.Errorf("retour : %q", loc)
	}
	// The fields of another type are not kept.
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules WHERE equipment_id = 1 AND name = 'Caméra hall' AND kind = 'port-forward' AND protocol = 'tcp'
		AND outside = 'WAN' AND external_port = '8443' AND internal_address = '10.20.0.21' AND internal_port = '443'
		AND allowed_source = '198.51.100.7, 203.0.113.0/24' AND source_network = '' AND translated_address = '' AND enabled = 1 AND note = 'Accès mainteneur' AND retired_at IS NULL`); n != 1 {
		t.Fatal("redirection de port non normalisée")
	}
	poster(base+"/new", url.Values{"name": {"Serveur"}, "kind": {"one-to-one"}, "protocol": {"udp"}, "outside": {"203.0.113.10"},
		"external_port": {"80"}, "internal_address": {"10.20.0.10"}, "internal_port": {"80"}}, "marc", http.StatusSeeOther)
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules WHERE name = 'Serveur' AND kind = 'one-to-one' AND protocol = 'any' AND outside = '203.0.113.10'
		AND external_port = '' AND internal_port = '' AND enabled = 0`); n != 1 {
		t.Fatal("NAT 1:1 non normalisé")
	}
	poster(base+"/new", url.Values{"name": {"Sortie LAN"}, "kind": {"outbound"}, "protocol": {"any"}, "outside": {"WAN"},
		"source_network": {"10.20.0.7/24"}, "internal_address": {"10.20.0.10"}, "allowed_source": {"198.51.100.7"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules WHERE name = 'Sortie LAN' AND kind = 'outbound' AND source_network = '10.20.0.0/24'
		AND translated_address = '' AND internal_address = '' AND allowed_source = ''`); n != 1 {
		t.Fatal("NAT sortant non normalisé")
	}
	if n := compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.site_nat_rule_created' AND detail = 'FW-01 · Caméra hall · Clinique Nord'`); n != 1 {
		t.Error("journal de la création")
	}

	regles := lire("GET", "/sites/1/equipment/1?vue=rules", nil, "marc")
	contient(t, "règles", regles, `<span class="badge mono">3</span>`,
		`>Caméra hall</a>`, `Redirection de port · TCP`, `<span class="mono">WAN:8443</span>`, `<span class="mono">10.20.0.21:443</span> (<a href="/sites/1/equipment/2">cam-0001</a>)`,
		`NAT 1:1`, `<span class="mono">203.0.113.10</span>`, `<span class="mono">10.20.0.10</span> (<a href="/sites/1/equipment/3">SRV-01</a>)`,
		`NAT sortant`, `<span class="mono">10.20.0.0/24</span>`, `Adresse de l&#39;interface`,
		`<span class="badge ok">Active</span>`, `<span class="badge">Inactive</span>`,
		`<dialog class="dlg" id="nat-1" data-fenetre>`, `name="external_port" value="8443"`)
	// The camera's sheet says who exposes it; the server's rule is disabled.
	cam := lire("GET", "/sites/1/equipment/2", nil, "zoe")
	contient(t, "caméra", cam, `Exposé par <a href="/sites/1/equipment/1?vue=rules#rules">FW-01</a> : <span class="mono">203.0.113.10:8443</span> (TCP)`)
	exclut(t, "serveur", lire("GET", "/sites/1/equipment/3", nil, "marc"), "Exposé par")

	// Refused inputs: the rules tab, its window open with the input, 400.
	for cas, f := range map[string]url.Values{
		"nom":         {"kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"80"}, "internal_address": {"10.20.0.21"}},
		"type":        {"name": {"x"}, "kind": {"pat"}},
		"protocole":   {"name": {"x"}, "kind": {"port-forward"}, "protocol": {"any"}, "outside": {"WAN"}, "external_port": {"80"}, "internal_address": {"10.20.0.21"}},
		"extérieur":   {"name": {"x"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "external_port": {"80"}, "internal_address": {"10.20.0.21"}},
		"port":        {"name": {"x"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"70000"}, "internal_address": {"10.20.0.21"}},
		"plage":       {"name": {"x"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"90-80"}, "internal_address": {"10.20.0.21"}},
		"plages":      {"name": {"x"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"80-90"}, "internal_address": {"10.20.0.21"}, "internal_port": {"80-85"}},
		"intérieur":   {"name": {"x"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"80"}, "internal_address": {"cam"}},
		"source":      {"name": {"x"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"80"}, "internal_address": {"10.20.0.21"}, "allowed_source": {"10.0.0.0/33"}},
		"adresse 1:1": {"name": {"x"}, "kind": {"one-to-one"}, "outside": {"WAN"}, "internal_address": {"10.20.0.21"}},
		"réseau":      {"name": {"x"}, "kind": {"outbound"}, "protocol": {"any"}},
		"traduite":    {"name": {"x"}, "kind": {"outbound"}, "protocol": {"any"}, "source_network": {"10.20.0.0/24"}, "translated_address": {"WAN"}},
	} {
		corps := poster(base+"/new", f, "marc", http.StatusBadRequest)
		contient(t, cas, corps, `class="badge ko"`, `<dialog class="dlg" id="nat-0" data-fenetre open>`, `id="rules"`)
	}
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules`); n != 3 {
		t.Errorf("%d règles après les refus", n)
	}

	// Edit: the window comes with the rule; another device's rule is not
	// reached through this sheet.
	poster(base+"/1", url.Values{"name": {"Caméra hall"}, "kind": {"port-forward"}, "protocol": {"tcp-udp"}, "outside": {"WAN"},
		"external_port": {"8000-8010"}, "internal_address": {"10.20.0.21"}, "internal_port": {"9000-9010"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules WHERE id = 1 AND protocol = 'tcp-udp' AND external_port = '8000-8010' AND internal_port = '9000-9010' AND allowed_source = ''`); n != 1 {
		t.Error("modification")
	}
	contient(t, "caméra", lire("GET", "/sites/1/equipment/2", nil, "marc"), `<span class="mono">203.0.113.10:8000-8010</span> (TCP&#43;UDP)`)
	poster("/sites/1/equipment/4/nat/1", url.Values{"name": {"x"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "marc", http.StatusNotFound)
	poster("/sites/1/equipment/4/nat/new", url.Values{"name": {"x"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "marc", http.StatusNotFound)
	// Without a script, the window opens from the URL.
	contient(t, "fenêtre", lire("GET", "/sites/1/equipment/1?vue=rules&rule=2", nil, "marc"), `<dialog class="dlg" id="nat-2" data-fenetre open>`)

	// Read-only: the rules, neither window nor form.
	lecture := lire("GET", "/sites/1/equipment/1?vue=rules", nil, "zoe")
	contient(t, "lecture", lecture, `>Caméra hall<`, `(<a href="/sites/1/equipment/2">cam-0001</a>)`)
	exclut(t, "lecture", lecture, `<dialog class="dlg" id="nat-`, `data-ouvre="nat-`)
	for _, c := range []string{base + "/new", base + "/1", base + "/1/retire"} {
		poster(c, url.Values{"name": {"x"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "zoe", http.StatusForbidden)
	}

	// A router or firewall with rules keeps its type.
	poster("/sites/1/equipment/1", url.Values{"nom": {"FW-01"}, "type": {"switch"}}, "marc", http.StatusBadRequest)
	poster("/sites/1/equipment/1", url.Values{"nom": {"FW-01"}, "type": {"routeur"}}, "marc", http.StatusSeeOther)

	// Removal: kept in the base, gone from the sheets.
	loc = poster(base+"/1/retire", nil, "marc", http.StatusSeeOther)
	if !strings.HasPrefix(loc, "/sites/1/equipment/1?vue=rules#rules") {
		t.Errorf("retour du retrait : %q", loc)
	}
	if n := compter(`SELECT COUNT(*) FROM site_nat_rules WHERE id = 1 AND retired_at IS NOT NULL`); n != 1 {
		t.Error("retrait")
	}
	if n := compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.site_nat_rule_retired'`); n != 1 {
		t.Error("journal du retrait")
	}
	exclut(t, "caméra", lire("GET", "/sites/1/equipment/2", nil, "marc"), "Exposé par")
	poster(base+"/1", url.Values{"name": {"x"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "marc", http.StatusNotFound)

	// The device removed: its rules no longer expose anything.
	poster(base+"/2", url.Values{"name": {"Serveur"}, "kind": {"one-to-one"}, "outside": {"203.0.113.10"}, "internal_address": {"10.20.0.10"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	contient(t, "serveur", lire("GET", "/sites/1/equipment/3", nil, "marc"), `: <span class="mono">203.0.113.10</span> (NAT 1:1)`)
	poster("/sites/1/equipment/1/retire", nil, "marc", http.StatusSeeOther)
	exclut(t, "serveur", lire("GET", "/sites/1/equipment/3", nil, "marc"), "Exposé par")
}

// TestNATExport: the rules have their sheet in the workbook.
func TestNATExport(t *testing.T) {
	lire, _, poster := natBench(t)
	poster("/sites/1/equipment/1/nat/new", url.Values{"name": {"Caméra hall"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"},
		"external_port": {"8443"}, "internal_address": {"10.20.0.21"}, "internal_port": {"443"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	poster("/sites/1/equipment/1/nat/new", url.Values{"name": {"Sortie LAN"}, "kind": {"outbound"}, "protocol": {"any"}, "source_network": {"10.20.0.0/24"}}, "marc", http.StatusSeeOther)
	c := lireClasseur(t, []byte(lire("GET", "/sites/1/export.xlsx", nil, "zoe")))
	contient(t, "classeur", c, `<sheet name="Règles NAT"`, `>Caméra hall<`, `>FW-01<`, `>cam-0001<`, `>Redirection de port<`, `>8443<`, `>Sortie LAN<`, `>10.20.0.0/24<`, `>Adresse de l&#39;interface<`)
}

// TestPortRange: a port or a range, from 1 to 65535, in order.
func TestPortRange(t *testing.T) {
	for in, want := range map[string]string{"443": "443", " 8000 - 8010 ": "8000-8010", "1-65535": "1-65535", "80-80": "80"} {
		if got, ok := portRange(in); !ok || got.String() != want {
			t.Errorf("%q : %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "0", "65536", "90-80", "http", "80-", "-80", "1-2-3"} {
		if _, ok := portRange(in); ok {
			t.Errorf("%q accepté", in)
		}
	}
}

// TestNATTabKeptOnSave: saving the sheet's main form from the rules tab
// returns to it, refused or not; from the ports tab, or on a device without
// tabs, to the sheet as before.
func TestNATTabKeptOnSave(t *testing.T) {
	lire, _, poster := natBench(t)
	// The address of a redirection, without the body that follows it.
	chemin := func(loc string) string { return loc[:strings.IndexByte(loc+"<", '<')] }
	contient(t, "onglet règles", lire("GET", "/sites/1/equipment/1?vue=rules", nil, "marc"), `<input type="hidden" name="vue" value="rules">`)
	exclut(t, "onglet ports", lire("GET", "/sites/1/equipment/1", nil, "marc"), `name="vue"`)
	exclut(t, "switch", lire("GET", "/sites/1/equipment/4?vue=rules", nil, "marc"), `name="vue"`)
	if loc := chemin(poster("/sites/1/equipment/1", url.Values{"nom": {"FW-01"}, "type": {"pare-feu"}, "vue": {"rules"}}, "marc", http.StatusSeeOther)); loc != "/sites/1/equipment/1?vue=rules#rules" {
		t.Errorf("retour depuis les règles : %q", loc)
	}
	if loc := chemin(poster("/sites/1/equipment/1", url.Values{"nom": {"FW-01"}, "type": {"pare-feu"}}, "marc", http.StatusSeeOther)); loc != "/sites/1/equipment/1" {
		t.Errorf("retour depuis les ports : %q", loc)
	}
	corps := poster("/sites/1/equipment/1", url.Values{"nom": {" "}, "type": {"pare-feu"}, "vue": {"rules"}}, "marc", http.StatusBadRequest)
	contient(t, "refus depuis les règles", corps, `id="rules"`, `<input type="hidden" name="vue" value="rules">`)
	exclut(t, "refus depuis les règles", corps, `id="ports"`)
	// A device that loses the tabs returns to its sheet.
	if loc := chemin(poster("/sites/1/equipment/1", url.Values{"nom": {"FW-01"}, "type": {"switch"}, "vue": {"rules"}}, "marc", http.StatusSeeOther)); loc != "/sites/1/equipment/1" {
		t.Errorf("retour d'un switch : %q", loc)
	}
}

// TestNATRefusedOnce: a refused rule says why once, in its window; the
// internal port's hint is the external port only when that one is valid.
func TestNATRefusedOnce(t *testing.T) {
	_, _, poster := natBench(t)
	f := url.Values{"name": {"x"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"70000"}, "internal_address": {"10.20.0.21"}}
	corps := poster("/sites/1/equipment/1/nat/new", f, "marc", http.StatusBadRequest)
	if n := strings.Count(corps, `class="badge ko"`); n != 1 {
		t.Errorf("%d messages d'erreur", n)
	}
	if i, j := strings.Index(corps, `class="badge ko"`), strings.Index(corps, `<dialog class="dlg" id="nat-0"`); i < j {
		t.Error("message hors de la fenêtre")
	}
	contient(t, "port invalide", corps, `name="internal_port" value="" placeholder="443"`)
	exclut(t, "port invalide", corps, `placeholder="70000"`)
	f.Set("external_port", " 8443 ")
	f.Set("internal_address", "cam")
	contient(t, "port valide", poster("/sites/1/equipment/1/nat/new", f, "marc", http.StatusBadRequest), `name="internal_port" value="" placeholder="8443"`)
}

// TestNATValidateLengths: lengths count characters, and every field is
// bounded with its own error.
func TestNATValidateLengths(t *testing.T) {
	pf := func(mod func(*NATRule)) NATRule {
		r := NATRule{Name: "R", Kind: NATPortForward, Protocol: "tcp", Outside: "WAN", ExternalPort: "443", InternalAddress: "10.20.0.21"}
		mod(&r)
		return r
	}
	ob := func(mod func(*NATRule)) NATRule {
		r := NATRule{Name: "R", Kind: NATOutbound, SourceNetwork: "10.0.0.0/8"}
		mod(&r)
		return r
	}
	// Distinct addresses, comma-separated: the stored form (", ") is longer
	// than the input, and the cap is on the stored form.
	list := func(n int) string {
		l := make([]string, n)
		for i := range l {
			l[i] = fmt.Sprintf("10.0.%d.%d", i/250, 1+i%250)
		}
		return strings.Join(l, ",")
	}
	sources, tooMany := list(90), list(120)
	for nom, x := range map[string]struct {
		r   NATRule
		cle string
	}{
		"nom 80 accentué":     {pf(func(r *NATRule) { r.Name = strings.Repeat("é", 80) }), ""},
		"nom 81":              {pf(func(r *NATRule) { r.Name = strings.Repeat("é", 81) }), "sitedoc.error.nat_name"},
		"nom vide":            {pf(func(r *NATRule) { r.Name = " " }), "sitedoc.error.name"},
		"extérieur 60":        {pf(func(r *NATRule) { r.Outside = strings.Repeat("é", 60) }), ""},
		"extérieur 61":        {pf(func(r *NATRule) { r.Outside = strings.Repeat("é", 61) }), "sitedoc.error.nat_outside"},
		"port long":           {pf(func(r *NATRule) { r.ExternalPort = strings.Repeat("0", 100) + "80" }), "sitedoc.error.nat_port"},
		"port interne long":   {pf(func(r *NATRule) { r.InternalPort = strings.Repeat("0", 100) + "80" }), "sitedoc.error.nat_port"},
		"adresse zone longue": {pf(func(r *NATRule) { r.InternalAddress = "fe80::1%" + strings.Repeat("e", 100) }), "sitedoc.error.nat_inside"},
		"sources under cap":   {pf(func(r *NATRule) { r.AllowedSource = sources }), ""},
		"sources over cap":    {pf(func(r *NATRule) { r.AllowedSource = tooMany }), "sitedoc.error.nat_source"},
		"sources raw flood":   {pf(func(r *NATRule) { r.AllowedSource = strings.Repeat("10.0.0.1 ", 1000) }), "sitedoc.error.nat_source"},
		"note 2000":           {pf(func(r *NATRule) { r.Note = strings.Repeat("é", 2000) }), ""},
		"note 2001":           {pf(func(r *NATRule) { r.Note = strings.Repeat("é", 2001) }), "sitedoc.error.nat_note"},
		"réseau long":         {ob(func(r *NATRule) { r.SourceNetwork = strings.Repeat("0", 100) + "10.0.0.0/8" }), "sitedoc.error.nat_network"},
		"traduite longue":     {ob(func(r *NATRule) { r.TranslatedAddress = "fe80::1%" + strings.Repeat("e", 100) }), "sitedoc.error.address"},
	} {
		err := x.r.validate()
		var refus ErrSaisie
		switch {
		case x.cle == "" && err != nil:
			t.Errorf("%s : refusé (%v)", nom, err)
		case x.cle != "" && (!errors.As(err, &refus) || refus.Cle != x.cle):
			t.Errorf("%s : %v, attendu %s", nom, err, x.cle)
		}
	}
}

// TestNATSourcesSaveBack: a stored rule validates again unchanged, whatever
// separators the list was typed with.
func TestNATSourcesSaveBack(t *testing.T) {
	l := make([]string, 0, 90)
	for i := 0; i < 90; i++ {
		l = append(l, fmt.Sprintf("10.0.%d.%d", i/250, 1+i%250))
	}
	r := NATRule{Name: "R", Kind: NATPortForward, Protocol: "tcp", Outside: "WAN", ExternalPort: "443",
		InternalAddress: "10.0.0.2", AllowedSource: strings.Join(l, ",")}
	if err := r.validate(); err != nil {
		t.Fatalf("first save refused: %v", err)
	}
	stored := r.AllowedSource
	if err := r.validate(); err != nil {
		t.Fatalf("stored rule (%d characters) cannot be saved back: %v", len(stored), err)
	}
	if r.AllowedSource != stored {
		t.Fatalf("normalization is not stable: %q then %q", stored, r.AllowedSource)
	}
}

// TestNATExportTarget: the target device's column has its own title.
func TestNATExportTarget(t *testing.T) {
	lire, _, poster := natBench(t)
	poster("/sites/1/equipment/1/nat/new", url.Values{"name": {"Caméra hall"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"},
		"external_port": {"8443"}, "internal_address": {"10.20.0.21"}, "enabled": {"1"}}, "marc", http.StatusSeeOther)
	c := lireClasseur(t, []byte(lire("GET", "/sites/1/export.xlsx", nil, "zoe")))
	contient(t, "classeur", c, `>Équipement cible<`)
}

// TestNATStaleDevice: a device that stopped being a router or firewall
// since it was read takes no rule.
func TestNATStaleDevice(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"fenetre": {"1"}, "nom": {"FW-01"}, "type": {"pare-feu"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	ctx := context.Background()
	e, err := lireEquipement(ctx, d, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE site_equipements SET type = 'switch' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	r := NATRule{Name: "R", Kind: NATOutbound, SourceNetwork: "10.0.0.0/8"}
	if _, err := saveNATRule(ctx, d, &app.Utilisateur{ID: 2, Nom: "Marc"}, site{1, "Clinique Nord"}, e, &r); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("règle sur un switch : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_nat_rules`); n != 0 {
		t.Errorf("%d règles", n)
	}
}

// TestNATCountConcurrent: simultaneous creations never pass the limit.
func TestNATCountConcurrent(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"fenetre": {"1"}, "nom": {"FW-01"}, "type": {"pare-feu"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	for range natRulesMax - 2 {
		if _, err := d.DB.Exec(`INSERT INTO site_nat_rules (equipment_id, name, kind, source_network, created_at, updated_at) VALUES (1, 'x', 'outbound', '10.0.0.0/8', 1, 1)`); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			envoyer("POST", "/sites/1/equipment/1/nat/new", url.Values{"name": {"y"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "marc")
		})
	}
	wg.Wait()
	if n := compter(t, d, `SELECT COUNT(*) FROM site_nat_rules WHERE retired_at IS NULL`); n != natRulesMax {
		t.Errorf("%d règles, attendu %d", n, natRulesMax)
	}
}
