package identifiants

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// TestWebOrigins: one origin per open web port the scan read, with the
// right scheme and an explicit port off 80 and 443; https and http when
// nothing is known or no web port is open.
func TestWebOrigins(t *testing.T) {
	for _, c := range []struct {
		a    WebAddress
		want []string
	}{
		{WebAddress{IP: "192.0.2.10"}, []string{"https://192.0.2.10", "http://192.0.2.10"}},
		{WebAddress{IP: "192.0.2.10", Scanned: true, Ports: []int{8443, 22, 80, 8080, 443, 554}}, []string{"http://192.0.2.10", "https://192.0.2.10", "http://192.0.2.10:8080", "https://192.0.2.10:8443"}},
		{WebAddress{IP: "192.0.2.10", Scanned: true, Ports: []int{22}}, []string{"https://192.0.2.10", "http://192.0.2.10"}},
		{WebAddress{IP: "192.0.2.10", Scanned: true}, []string{"https://192.0.2.10", "http://192.0.2.10"}},
		{WebAddress{IP: "fd00::1", Scanned: true, Ports: []int{8443}}, []string{"https://[fd00::1]:8443"}},
		{WebAddress{IP: "fd00::1"}, []string{"https://[fd00::1]", "http://[fd00::1]"}},
		{WebAddress{IP: "not an address"}, nil},
		{WebAddress{IP: ""}, nil},
	} {
		if got := webOrigins(c.a); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.a, got, c.want)
		}
	}
}

// TestCSVField: RFC 4180 quoting, the value byte for byte otherwise: no
// trimming, no formula prefix, CR and LF kept as they are.
func TestCSVField(t *testing.T) {
	for in, want := range map[string]string{
		"admin":        "admin",
		"":             "",
		"=1+2":         "=1+2",
		"a,b":          `"a,b"`,
		`say "hi"`:     `"say ""hi"""`,
		"two\r\nlines": "\"two\r\nlines\"",
		"lf\nonly":     "\"lf\nonly\"",
		" padded ":     `" padded "`,
		"tab\t":        "\"tab\t\"",
		"é€😀":          "é€😀",
	} {
		if got := csvField(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// exportHub is the hub with a technician who sees site 1 without the right
// to display values (Zoé, 7), and devices supplied in place of docsite.
func exportHub(t *testing.T, targets func(siteID int64) []WebTarget) (*app.Deps, http.Handler, map[int64]*http.Cookie) {
	t.Helper()
	d, h, c := hub(t)
	for _, q := range []string{
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (50, 'Read only', 0)`,
		`INSERT INTO utilisateurs (id, email, nom, role, groupe_droits_id, tous_sites, mdp_hash, cree_le) VALUES (7, 'zoe@exemple.fr', 'Zoé', 'technicien', 50, 1, 'x', 0)`,
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES ('` + store.HashJeton("session-7") + `', 7, 0, ` + strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + `, 'ok', 'totp')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	c[7] = &http.Cookie{Name: "relais_session", Value: "session-7"}
	avant := WebTargets
	WebTargets = func(_ context.Context, _ *app.Deps, siteID int64) ([]WebTarget, error) { return targets(siteID), nil }
	t.Cleanup(func() { WebTargets = avant })
	return d, h, c
}

// exportPost posts the export form, the elevation token in its field like
// a [data-elevation] form.
func exportPost(h http.Handler, site, format, jeton string, c *http.Cookie) string {
	f := url.Values{"format": {format}}
	if jeton != "" {
		f.Set("elevation", jeton)
	}
	w := envoyer(h, "POST", "/sites/"+site+"/credentials/export", f, c)
	return strconv.Itoa(w.Code) + "\n" + w.Header().Get("Content-Type") + "\n" + w.Header().Get("Content-Disposition") + "\n" + w.Header().Get("Cache-Control") + "\n" + w.Body.String()
}

// TestBrowserExport: one row per (credential, origin of a device that uses
// it); username/password pairs only; values byte for byte; one journal
// line without any value.
func TestBrowserExport(t *testing.T) {
	var switchs, printer, snmp, orphan, est int64
	d, h, c := exportHub(t, func(siteID int64) []WebTarget {
		if siteID != 1 {
			return []WebTarget{{Device: "SW-EST", CredentialID: est, Addresses: []WebAddress{{IP: "192.0.2.50"}}}}
		}
		return []WebTarget{
			{Device: "SW-01", CredentialID: switchs, Addresses: []WebAddress{{IP: "192.0.2.2", Scanned: true, Ports: []int{22, 443}}, {IP: "198.51.100.2"}}},
			{Device: "SW-02", CredentialID: switchs, Addresses: []WebAddress{{IP: "192.0.2.3", Scanned: true, Ports: []int{8080}}}},
			{Device: "PRN-01", CredentialID: printer, Addresses: []WebAddress{{IP: "192.0.2.9", Scanned: true, Ports: []int{80}}}},
			{Device: "UPS-01", CredentialID: snmp, Addresses: []WebAddress{{IP: "192.0.2.20"}}},
			// Another site's credential handed over by mistake: never exported.
			{Device: "SW-01", CredentialID: est, Addresses: []WebAddress{{IP: "192.0.2.2"}}},
		}
	})
	tricky := "=cmd|' /C calc'!A0, \"quoted\"\r\nnext "
	switchs = ajouter(t, d, Identifiant{Nom: "Switches", Portee: PorteeSite, SiteID: 1}, complet())
	printer = ajouter(t, d, Identifiant{Nom: "Printer", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampUser: "op,erator", agentproto.ChampPass: tricky})
	snmp = ajouter(t, d, Identifiant{Nom: "UPS community", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampSNMP: "community-nord"})
	orphan = ajouter(t, d, Identifiant{Nom: "Orphan", Portee: PorteeSite, SiteID: 1}, complet())
	ajouter(t, d, Identifiant{Nom: "Key only", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampUser: "root", agentproto.ChampCleSSH: "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n-----END OPENSSH PRIVATE KEY-----\n"})
	est = ajouter(t, d, Identifiant{Nom: "Est", Portee: PorteeSite, SiteID: 2}, map[string]string{agentproto.ChampUser: "est", agentproto.ChampPass: "est-secret"})
	_ = orphan

	jeton := eleve(t, d, c[marcNord.ID])
	got := exportPost(h, "1", "chrome", jeton, c[marcNord.ID])
	want := "200\ntext/csv; charset=utf-8\nattachment; filename=\"credentials-site-1-chrome.csv\"\nno-store\n" +
		"name,url,username,password,note\r\n" +
		"Clinique Nord – PRN-01,http://192.0.2.9/,\"op,erator\"," + csvField(tricky) + ",Printer\r\n" +
		"Clinique Nord – SW-01,https://192.0.2.2/,admin," + mdpEssai + ",Switches\r\n" +
		"Clinique Nord – SW-01,https://198.51.100.2/,admin," + mdpEssai + ",Switches\r\n" +
		"Clinique Nord – SW-01,http://198.51.100.2/,admin," + mdpEssai + ",Switches\r\n" +
		"Clinique Nord – SW-02,http://192.0.2.3:8080/,admin," + mdpEssai + ",Switches\r\n"
	if got != want {
		t.Errorf("chrome:\n%q\nwant\n%q", got, want)
	}
	got = exportPost(h, "1", "firefox", jeton, c[marcNord.ID])
	if !strings.HasPrefix(got, "200\n") || !strings.Contains(got, "\nurl,username,password,httpRealm,formActionOrigin,guid,timeCreated,timeLastUsed,timePasswordChanged\r\n"+
		"http://192.0.2.9,\"op,erator\","+csvField(tricky)+",,,,,,\r\n"+
		"https://192.0.2.2,admin,"+mdpEssai+",,,,,,\r\n") {
		t.Errorf("firefox:\n%q", got)
	}
	got = exportPost(h, "1", "safari", jeton, c[marcNord.ID])
	if !strings.HasPrefix(got, "200\n") || !strings.Contains(got, "\nTitle,URL,Username,Password,Notes,OTPAuth\r\n"+
		"Clinique Nord – PRN-01,http://192.0.2.9/,\"op,erator\","+csvField(tricky)+",Printer,\r\n") {
		t.Errorf("safari:\n%q", got)
	}
	for _, f := range []string{"chrome", "firefox", "safari"} {
		got := exportPost(h, "1", f, jeton, c[marcNord.ID])
		for _, x := range []string{"community-nord", "PRIVATE KEY", "est-secret", "192.0.2.20", "Orphan", enableEssai} {
			if strings.Contains(got, x) {
				t.Errorf("%s: %q exported", f, x)
			}
		}
	}

	// One journal line per export: who, site, format, counts; no value.
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credentials_browser_exported' AND acteur_id = ? AND detail = 'Clinique Nord · chrome · 2 · 5 · 1'`, marcNord.ID); n != 2 {
		t.Errorf("journal: %d chrome line(s)", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credentials_browser_exported'`); n != 6 {
		t.Errorf("journal: %d line(s)", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0 OR instr(detail, 'erator') > 0 OR instr(detail, 'calc') > 0`, mdpEssai); n != 0 {
		t.Error("value in the journal")
	}
	if got := journalDetail("fr", "Clinique Nord · chrome · 2 · 5 · 1"); got != "Clinique Nord · Chrome, Edge, Brave, Opera · 2 identifiants · 5 lignes · 1 écarté" {
		t.Errorf("journal detail: %q", got)
	}

	// Refusals, none logged and none with a value: no elevation, no right
	// to display values, a site not seen, an unknown format, a GET.
	avant := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credentials_browser_exported'`)
	zoe := eleve(t, d, c[7])
	for nom, x := range map[string]struct {
		got  string
		code string
	}{
		"no elevation":   {exportPost(h, "1", "chrome", "", c[marcNord.ID]), "403"},
		"no right":       {exportPost(h, "1", "chrome", zoe, c[7]), "403"},
		"other site":     {exportPost(h, "2", "chrome", jeton, c[marcNord.ID]), "404"},
		"unknown site":   {exportPost(h, "99", "chrome", jeton, c[marcNord.ID]), "404"},
		"unknown format": {exportPost(h, "1", "keepass", jeton, c[marcNord.ID]), "400"},
	} {
		if !strings.HasPrefix(x.got, x.code+"\n") || strings.Contains(x.got, mdpEssai) || strings.Contains(x.got, "est-secret") {
			t.Errorf("%s: %q", nom, x.got)
		}
	}
	if w := envoyer(h, "GET", "/sites/1/credentials/export", nil, c[admin.ID]); strings.Contains(w.Body.String(), mdpEssai) || w.Code == http.StatusOK {
		t.Errorf("GET: %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credentials_browser_exported'`); n != avant {
		t.Errorf("refusals logged: %d", n-avant)
	}
}

// TestBrowserExportSeveralCredentials: a device that uses several
// credentials names each row after the credential too.
func TestBrowserExportSeveralCredentials(t *testing.T) {
	var a, b int64
	d, h, c := exportHub(t, func(int64) []WebTarget {
		return []WebTarget{
			{Device: "FW-01", CredentialID: a, Addresses: []WebAddress{{IP: "192.0.2.1", Scanned: true, Ports: []int{443}}}},
			{Device: "FW-01", CredentialID: b, Addresses: []WebAddress{{IP: "192.0.2.1", Scanned: true, Ports: []int{443}}}},
		}
	})
	a = ajouter(t, d, Identifiant{Nom: "Admin", Portee: PorteeSite, SiteID: 1}, complet())
	b = ajouter(t, d, Identifiant{Nom: "Read only", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampUser: "viewer", agentproto.ChampPass: "v-secret"})
	got := exportPost(h, "1", "chrome", eleve(t, d, c[admin.ID]), c[admin.ID])
	for _, m := range []string{
		"\r\nClinique Nord – FW-01 – Admin,https://192.0.2.1/,admin," + mdpEssai + ",Admin\r\n",
		"\r\nClinique Nord – FW-01 – Read only,https://192.0.2.1/,viewer,v-secret,Read only\r\n",
	} {
		if !strings.Contains(got, m) {
			t.Errorf("without %q:\n%s", m, got)
		}
	}
}

// TestBrowserExportOnList: the list offers the export to whoever may
// display values, behind elevation; not to the others.
func TestBrowserExportOnList(t *testing.T) {
	d, h, c := exportHub(t, func(int64) []WebTarget { return nil })
	ajouter(t, d, Identifiant{Nom: "Switches", Portee: PorteeSite, SiteID: 1}, complet())
	corps := envoyer(h, "GET", "/sites/1/credentials", nil, c[marcNord.ID]).Body.String()
	for _, m := range []string{`data-ouvre="credentials-export"`, `<form method="post" action="/sites/1/credentials/export" data-elevation>`,
		`value="chrome" checked`, `value="firefox"`, `value="safari"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("list without %s", m)
		}
	}
	if strings.Contains(corps, `<p class="muted">`) {
		t.Error(`<p class="muted"> on the list`)
	}
	if corps := envoyer(h, "GET", "/sites/1/credentials", nil, c[7]).Body.String(); strings.Contains(corps, "credentials-export") {
		t.Error("export offered without the right to display values")
	}
}
