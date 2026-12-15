package docsite

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/store"
)

// qaBench: site 1 (marc and zoe, zoe read-only) and site 2 (nobody but
// the admin bruno), each with a firewall (WAN 203.0.113.5 and
// 2001:db8::5), a camera at 10.20.0.21; a
// client account (id 4) granted site 1 only, another (id 5) site 2 only.
func qaBench(t *testing.T) (func(m, c string, f url.Values, qui string) (int, string), func(q string, a ...any) int) {
	t.Helper()
	d, envoyer := hub(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le, client) VALUES
			(4, 'c1@exemple.test', 'Client1', 'technicien', 0, 'x', 1, 1), (5, 'c2@exemple.test', 'Client2', 'technicien', 0, 'x', 1, 1)`,
		`INSERT INTO client_sites (user_id, site_id, granted_at) VALUES (4, 1, 1), (5, 2, 1)`,
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES ('` + store.HashJeton("session-c1") + `', 4, 1, 9999999999, 'ok', 'totp'),
			('` + store.HashJeton("session-c2") + `', 5, 1, 9999999999, 'ok', 'totp')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	do := func(m, c string, f url.Values, qui string) (int, string) {
		w := envoyer(m, c, f, qui)
		return w.Code, w.Header().Get("Location") + w.Body.String()
	}
	for _, s := range []string{"1", "2"} {
		for _, f := range []url.Values{
			{"fenetre": {"1"}, "nom": {"FW-" + s}, "type": {"pare-feu"}, "adresse": {"10.20.0.1"},
				"if_nom": {"WAN", "WAN6", "LAN"}, "if_adresse": {"203.0.113.5", "2001:db8::5", "10.20.0.1"}},
			{"fenetre": {"1"}, "nom": {"cam-" + s}, "type": {"camera"}, "adresse": {"10.20.0.21"}},
		} {
			if c, _ := do("POST", "/sites/"+s+"/equipment/new", f, "bruno"); c != http.StatusSeeOther {
				t.Fatalf("site %s %s : %d", s, f.Get("nom"), c)
			}
		}
	}
	return do, func(q string, a ...any) int { return compter(t, d, q, a...) }
}

var qaRule = url.Values{"name": {"R"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"443"}, "internal_address": {"10.20.0.21"}, "enabled": {"1"}}

func TestQACloisonnement(t *testing.T) {
	do, n := qaBench(t)
	// ids: site 1 -> FW 1, cam 2 ; site 2 -> FW 3, cam 4.
	if c, _ := do("POST", "/sites/2/equipment/3/nat/new", url.Values{"name": {"Secret-Est"}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {"WAN"}, "external_port": {"22"}, "internal_address": {"10.20.0.21"}, "enabled": {"1"}, "note": {"note-est"}}, "bruno"); c != http.StatusSeeOther {
		t.Fatal(c)
	}
	if c, _ := do("POST", "/sites/1/equipment/1/nat/new", qaRule, "marc"); c != http.StatusSeeOther {
		t.Fatal(c)
	}
	// marc (site 1 only) against site 2.
	for _, cas := range []struct{ m, u string }{
		{"GET", "/sites/2/equipment/3?vue=rules"},
		{"GET", "/sites/2/equipment/4"},
		{"GET", "/sites/2/export.xlsx"},
		{"POST", "/sites/2/equipment/3/nat/new"},
		{"POST", "/sites/2/equipment/3/nat/1"},
		{"POST", "/sites/2/equipment/3/nat/1/retire"},
		{"POST", "/sites/1/equipment/3/nat/new"}, // device of site 2 through site 1
		{"POST", "/sites/1/equipment/3/nat/1"},   // idem, rule id of site 2
		{"POST", "/sites/1/equipment/3/nat/1/retire"},
		{"POST", "/sites/1/equipment/1/nat/1"}, // rule 1 is site 2's (created first)? checked below
		{"POST", "/sites/1/equipment/1/nat/1/retire"},
	} {
		var f url.Values
		if cas.m == "POST" {
			f = url.Values{"name": {"PWNED"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}
		}
		c, b := do(cas.m, cas.u, f, "marc")
		t.Logf("%s %s -> %d", cas.m, cas.u, c)
		if cas.u == "/sites/1/equipment/1/nat/1" || cas.u == "/sites/1/equipment/1/nat/1/retire" {
			continue // rule 1 = site 2's rule, belongs to equipment 3: must be 404
		}
		if c != http.StatusNotFound {
			t.Errorf("%s %s : %d, attendu 404", cas.m, cas.u, c)
		}
		if strings.Contains(b, "Secret-Est") || strings.Contains(b, "note-est") {
			t.Errorf("%s %s fuit des données du site 2", cas.m, cas.u)
		}
	}
	// Site 2's rule is rule id 1, site 1's is id 2. Forge: marc edits/retires id 1 through his own firewall.
	for _, u := range []string{"/sites/1/equipment/1/nat/1", "/sites/1/equipment/1/nat/1/retire"} {
		if c, _ := do("POST", u, url.Values{"name": {"PWNED"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "marc"); c != http.StatusNotFound {
			t.Errorf("%s : %d, attendu 404", u, c)
		}
	}
	if n(`SELECT COUNT(*) FROM site_nat_rules WHERE name = 'Secret-Est' AND retired_at IS NULL AND kind = 'port-forward'`) != 1 || n(`SELECT COUNT(*) FROM site_nat_rules WHERE name = 'PWNED'`) != 0 || n(`SELECT COUNT(*) FROM site_nat_rules`) != 2 {
		t.Fatal("règle du site 2 modifiée ou ajoutée depuis le site 1")
	}
	// An address shared by both sites: the site 2 rule never exposes cam-1, nor the other way round.
	_, cam1 := do("GET", "/sites/1/equipment/2", nil, "marc")
	if strings.Contains(cam1, ":22</span> (TCP)") {
		t.Error("cam-1 exposée par une règle du site 2")
	}
	if !strings.Contains(cam1, "203.0.113.5:443</span> (TCP)") {
		t.Error("cam-1 devrait être exposée par FW-1")
	}
	_, x := do("GET", "/sites/1/export.xlsx", nil, "marc")
	if strings.Contains(lireClasseur(t, []byte(x)), "Secret-Est") {
		t.Error("export du site 1 contient une règle du site 2")
	}
	// Clients: client 1 reads site 1 rules, cannot write; cannot see site 2; client 2 cannot see site 1.
	c, b := do("GET", "/sites/1/equipment/1?vue=rules", nil, "c1")
	if c != 200 || !strings.Contains(b, ">R<") || strings.Contains(b, "<dialog") || strings.Contains(b, "data-ouvre") {
		t.Errorf("client lit : %d dialog/ouvre présent=%v", c, strings.Contains(b, "<dialog"))
	}
	if c, b = do("GET", "/sites/1/equipment/2", nil, "c1"); c != 200 || !strings.Contains(b, "Exposé par") {
		t.Errorf("client : fiche caméra %d", c)
	}
	for _, u := range []string{"/sites/1/equipment/1/nat/new", "/sites/1/equipment/1/nat/2", "/sites/1/equipment/1/nat/2/retire"} {
		if c, _ = do("POST", u, url.Values{"name": {"PWNED"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "c1"); c != http.StatusForbidden && c != http.StatusNotFound {
			t.Errorf("client POST %s : %d", u, c)
		}
	}
	for _, u := range []string{"/sites/2/equipment/3?vue=rules", "/sites/2/equipment/4", "/sites/2/export.xlsx"} {
		if c, b = do("GET", u, nil, "c1"); c != 404 || strings.Contains(b, "Secret-Est") {
			t.Errorf("client1 GET %s : %d", u, c)
		}
	}
	for _, u := range []string{"/sites/2/equipment/3/nat/new", "/sites/2/equipment/3/nat/1", "/sites/2/equipment/3/nat/1/retire"} {
		if c, _ = do("POST", u, url.Values{"name": {"PWNED"}, "kind": {"outbound"}, "source_network": {"10.0.0.0/8"}}, "c1"); c != 403 && c != 404 {
			t.Errorf("client1 POST %s : %d", u, c)
		}
	}
	if c, _ = do("GET", "/sites/1/equipment/1?vue=rules", nil, "c2"); c != 404 {
		t.Errorf("client2 sur site 1 : %d", c)
	}
	if n(`SELECT COUNT(*) FROM site_nat_rules WHERE name = 'PWNED'`) != 0 || n(`SELECT COUNT(*) FROM site_nat_rules WHERE retired_at IS NOT NULL`) != 0 {
		t.Fatal("écriture client ou hors-site passée")
	}
	// Anonymous / unknown session.
	if c, _ = do("POST", "/sites/1/equipment/1/nat/new", qaRule, "inconnu"); c == 200 {
		t.Errorf("anonyme : %d", c)
	}
}

func TestQAInjection(t *testing.T) {
	do, _ := qaBench(t)
	xss := `"><script>alert(1)</script><img src=x onerror=alert(2)>`
	// Equipment name too: it appears in "Exposé par"; an interface's name,
	// offered as the outside end.
	if c, _ := do("POST", "/sites/1/equipment/1", url.Values{"nom": {`FW<b>x</b>"'`}, "type": {"pare-feu"}, "adresse": {"10.20.0.1"}}, "marc"); c != 303 {
		t.Fatal(c)
	}
	if c, b := do("POST", "/sites/1/equipment/1/ports", url.Values{"interfaces": {"1"}, "inom_0": {xss}, "iadr_0": {""}}, "marc"); c != 303 {
		t.Fatalf("%d %s", c, b)
	}
	f := url.Values{"name": {`=cmd|'/c calc'!A1 ` + xss}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {xss}, "external_port": {"443"},
		"internal_address": {"10.20.0.21"}, "enabled": {"1"}, "note": {`=HYPERLINK("http://x","y") ` + xss}}
	if c, b := do("POST", "/sites/1/equipment/1/nat/new", f, "marc"); c != 303 {
		t.Fatalf("%d %s", c, b)
	}
	f.Set("kind", "outbound")
	f.Set("name", "Sortie "+xss)
	f.Set("source_network", "10.20.0.0/24")
	f.Set("translated_address", "192.0.2.1")
	if c, b := do("POST", "/sites/1/equipment/1/nat/new", f, "marc"); c != 303 {
		t.Fatalf("%d %s", c, b)
	}
	for _, u := range []string{"/sites/1/equipment/1?vue=rules", "/sites/1/equipment/1?vue=rules&rule=1", "/sites/1/equipment/2", "/sites/1/equipment/1"} {
		_, b := do("GET", u, nil, "marc")
		for _, bad := range []string{"<script>alert", "<img src=x", "<b>x</b>"} {
			if strings.Contains(b, bad) {
				t.Errorf("%s : non échappé %q", u, bad)
			}
		}
	}
	// Refused input echoed back.
	g := url.Values{"name": {xss}, "kind": {"port-forward"}, "protocol": {"tcp"}, "outside": {xss}, "external_port": {"0"}, "internal_address": {xss}}
	c, b := do("POST", "/sites/1/equipment/1/nat/new", g, "marc")
	if c != 400 || strings.Contains(b, "<script>alert") || strings.Contains(b, "<img src=x") {
		t.Errorf("écho du refus : %d", c)
	}
	// Export: text (inline string), never a formula.
	_, x := do("GET", "/sites/1/export.xlsx", nil, "marc")
	cl := lireClasseur(t, []byte(x))
	if strings.Contains(cl, "<f>") || strings.Contains(cl, "<script>") {
		t.Error("export : formule ou balise brute")
	}
	i := strings.Index(cl, "=cmd")
	if i < 0 {
		t.Fatal("règle absente de l'export")
	}
	t.Logf("cellule export : %s", cl[max(0, i-80):i+60])
}

func TestQAValidation(t *testing.T) {
	do, n := qaBench(t)
	post := func(mod func(url.Values)) int {
		f := url.Values{}
		for k, v := range qaRule {
			f[k] = v
		}
		mod(f)
		c, _ := do("POST", "/sites/1/equipment/1/nat/new", f, "marc")
		return c
	}
	type cas struct {
		nom string
		mod func(url.Values)
		ok  bool
	}
	for _, x := range []cas{
		{"port 0", func(f url.Values) { f.Set("external_port", "0") }, false},
		{"port 65536", func(f url.Values) { f.Set("external_port", "65536") }, false},
		{"port 65535", func(f url.Values) { f.Set("external_port", "65535") }, true},
		{"port 1", func(f url.Values) { f.Set("external_port", "1") }, true},
		{"port négatif", func(f url.Values) { f.Set("external_port", "-1") }, false},
		{"port +80", func(f url.Values) { f.Set("external_port", "+80") }, true}, // lenient? informational
		{"port 08", func(f url.Values) { f.Set("external_port", "080") }, true},
		{"plage inversée", func(f url.Values) { f.Set("external_port", "90-80") }, false},
		{"plage 0-10", func(f url.Values) { f.Set("external_port", "0-10") }, false},
		{"plage 1-65536", func(f url.Values) { f.Set("external_port", "1-65536") }, false},
		{"plage + interne différent", func(f url.Values) { f.Set("external_port", "80-90"); f.Set("internal_port", "80-85") }, false},
		{"plage + interne même taille", func(f url.Values) { f.Set("external_port", "80-90"); f.Set("internal_port", "100-110") }, true},
		{"externe simple, interne plage", func(f url.Values) { f.Set("internal_port", "100-110") }, false},
		{"plage externe, interne simple", func(f url.Values) { f.Set("external_port", "80-90"); f.Set("internal_port", "100") }, true},
		{"interne 0", func(f url.Values) { f.Set("internal_port", "0") }, false},
		{"interne 70000", func(f url.Values) { f.Set("internal_port", "70000") }, false},
		{"ipv6 interne", func(f url.Values) { f.Set("internal_address", "2001:db8::10") }, true},
		{"ipv6 avec zone", func(f url.Values) { f.Set("internal_address", "fe80::1%eth0") }, true}, // informational
		{"ipv4 invalide", func(f url.Values) { f.Set("internal_address", "10.20.0.256") }, false},
		{"adresse interne vide", func(f url.Values) { f.Set("internal_address", "") }, false},
		{"adresse interne CIDR", func(f url.Values) { f.Set("internal_address", "10.20.0.0/24") }, false},
		{"source CIDR /33", func(f url.Values) { f.Set("allowed_source", "10.0.0.0/33") }, false},
		{"source ipv6 /129", func(f url.Values) { f.Set("allowed_source", "2001:db8::/129") }, false},
		{"source ipv6 ok", func(f url.Values) { f.Set("allowed_source", "2001:db8::/32, 198.51.100.1") }, true},
		{"kind inconnu", func(f url.Values) { f.Set("kind", "snat") }, false},
		{"kind vide", func(f url.Values) { f.Del("kind") }, false},
		{"protocol inconnu", func(f url.Values) { f.Set("protocol", "icmp") }, false},
		{"protocol vide (any→refus pf)", func(f url.Values) { f.Del("protocol") }, false},
		{"protocol any redirection", func(f url.Values) { f.Set("protocol", "any") }, false},
		{"protocol TCP majuscule", func(f url.Values) { f.Set("protocol", "TCP") }, false},
		{"nom vide", func(f url.Values) { f.Set("name", "  ") }, false},
		{"nom 80", func(f url.Values) { f.Set("name", strings.Repeat("a", 80)) }, true},
		{"nom 80 caractères accentués (160 octets : la limite compte des caractères)", func(f url.Values) { f.Set("name", strings.Repeat("é", 80)) }, true},
		{"nom 81 octets+", func(f url.Values) { f.Set("name", strings.Repeat("a", 81)) }, false},
		{"extérieur 61", func(f url.Values) { f.Set("outside", strings.Repeat("a", 61)) }, false},
		{"1:1 sans IP publique", func(f url.Values) { f.Set("kind", "one-to-one"); f.Set("outside", "WAN") }, false},
		{"1:1 ok", func(f url.Values) { f.Set("kind", "one-to-one"); f.Set("outside", "203.0.113.5") }, true},
		{"1:1 ipv6", func(f url.Values) { f.Set("kind", "one-to-one"); f.Set("outside", "2001:db8::5") }, true},
		{"sortant sans réseau", func(f url.Values) { f.Set("kind", "outbound") }, false},
		{"sortant /24 ok", func(f url.Values) { f.Set("kind", "outbound"); f.Set("source_network", "10.1.2.3/24") }, true},
		{"sortant ipv6", func(f url.Values) { f.Set("kind", "outbound"); f.Set("source_network", "fd00::/8") }, true},
		{"sortant /33", func(f url.Values) { f.Set("kind", "outbound"); f.Set("source_network", "10.0.0.0/33") }, false},
		{"sortant traduite invalide", func(f url.Values) {
			f.Set("kind", "outbound")
			f.Set("source_network", "10.0.0.0/8")
			f.Set("translated_address", "1.2.3")
		}, false},
		{"sortant traduite CIDR", func(f url.Values) {
			f.Set("kind", "outbound")
			f.Set("source_network", "10.0.0.0/8")
			f.Set("translated_address", "1.2.3.0/24")
		}, false},
		{"note 2000", func(f url.Values) { f.Set("note", strings.Repeat("n", natNoteMax)) }, true},
		{"note très longue 1 Mo", func(f url.Values) { f.Set("note", strings.Repeat("n", 1<<20)) }, false},
	} {
		before := n(`SELECT COUNT(*) FROM site_nat_rules`)
		c := post(x.mod)
		got := c == http.StatusSeeOther
		after := n(`SELECT COUNT(*) FROM site_nat_rules`)
		if got != x.ok || (got && after != before+1) || (!got && after != before) || (!got && c != 400) {
			t.Errorf("%s : code %d, attendu ok=%v (lignes %d→%d)", x.nom, c, x.ok, before, after)
		}
	}
	// Fields of another type are not kept (1:1 and outbound).
	post(func(f url.Values) {
		f.Set("name", "Mix")
		f.Set("kind", "one-to-one")
		f.Set("outside", "203.0.113.5")
		f.Set("source_network", "10.0.0.0/8")
		f.Set("translated_address", "1.1.1.1")
		f.Set("external_port", "80")
		f.Set("internal_port", "81")
		f.Set("protocol", "udp")
	})
	if n(`SELECT COUNT(*) FROM site_nat_rules WHERE name='Mix' AND source_network='' AND translated_address='' AND external_port='' AND internal_port='' AND protocol='any'`) != 1 {
		t.Error("champs d'un autre type gardés (1:1)")
	}
	post(func(f url.Values) {
		f.Set("name", "Mix2")
		f.Set("kind", "outbound")
		f.Set("source_network", "10.0.0.0/8")
		f.Set("allowed_source", "1.2.3.4")
		f.Set("external_port", "80")
		f.Set("internal_port", "81")
		f.Set("internal_address", "10.20.0.21")
	})
	if n(`SELECT COUNT(*) FROM site_nat_rules WHERE name='Mix2' AND allowed_source='' AND external_port='' AND internal_port='' AND internal_address=''`) != 1 {
		t.Error("champs d'un autre type gardés (sortant)")
	}
	// Modifying a rule to another kind purges the old fields.
	// 257th rule on a firewall.
	for k := 0; n(`SELECT COUNT(*) FROM site_nat_rules WHERE equipment_id=1 AND retired_at IS NULL`) < natRulesMax; k++ {
		if c := post(func(f url.Values) { f.Set("name", "bulk") }); c != 303 {
			t.Fatalf("bulk %d : %d", k, c)
		}
	}
	if c := post(func(f url.Values) {}); c != 400 {
		t.Errorf("257e règle : %d", c)
	}
	// Retiring one frees a slot (limit counts active rules).
	var id int64
	_ = id
	if c, _ := do("POST", "/sites/1/equipment/1/nat/1/retire", nil, "marc"); c != 303 {
		t.Errorf("retrait : %d", c)
	}
	if c := post(func(f url.Values) {}); c != 303 {
		t.Errorf("après retrait : %d", c)
	}
	// Edit via POST of an id that doesn't exist / non numeric / negative / huge.
	for _, id := range []string{"0", "-3", "abc", "99999999999999999999", "999"} {
		c, _ := do("POST", "/sites/1/equipment/1/nat/"+id, qaRule, "marc")
		if c != 404 {
			t.Errorf("id %q : %d", id, c)
		}
	}
	// Equipment type mismatch: switch cannot carry rules; type change once rules exist.
	if c, _ := do("POST", "/sites/1/equipment/2/nat/new", qaRule, "marc"); c != 404 {
		t.Errorf("règle sur caméra : %d", c)
	}
	// GET on the write routes.
	if c, _ := do("GET", "/sites/1/equipment/1/nat/new", nil, "marc"); c != 405 && c != 404 {
		t.Errorf("GET nat/new : %d", c)
	}
}

// Changing router<->firewall stays possible; a retired firewall's rules do not expose; sheet of a retired device.
func TestQARetraitEtType(t *testing.T) {
	do, _ := qaBench(t)
	do("POST", "/sites/1/equipment/1/nat/new", qaRule, "marc")
	if c, _ := do("POST", "/sites/1/equipment/1", url.Values{"nom": {"FW-1"}, "type": {"routeur"}, "adresse": {"10.20.0.1"}}, "marc"); c != 303 {
		t.Errorf("pare-feu → routeur : %d", c)
	}
	if c, _ := do("POST", "/sites/1/equipment/1", url.Values{"nom": {"FW-1"}, "type": {"serveur"}, "adresse": {"10.20.0.1"}}, "marc"); c != 400 {
		t.Errorf("routeur avec règles → serveur : %d", c)
	}
	// Target retired: rule still listed but no link, and no "Exposé par" on a retired device (404).
	do("POST", "/sites/1/equipment/2/retire", nil, "marc")
	_, b := do("GET", "/sites/1/equipment/1?vue=rules", nil, "marc")
	if strings.Contains(b, `href="/sites/1/equipment/2"`) {
		t.Error("lien vers un équipement retiré")
	}
	if c, _ := do("GET", "/sites/1/equipment/2", nil, "marc"); c != 404 {
		t.Errorf("fiche retirée : %d", c)
	}
	// Export without any rule: no NAT sheet.
	_, x := do("GET", "/sites/2/export.xlsx", nil, "bruno")
	if strings.Contains(lireClasseur(t, []byte(x)), "Règles NAT") {
		t.Error("feuille NAT sans règle")
	}
}
