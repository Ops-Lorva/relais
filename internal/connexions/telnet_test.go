package connexions

import (
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"testing"
)

// TestAddTelnetElevated: declaring a telnet address follows the SSH rule:
// adresses.gerer or ssh.declare, under an elevated session; any reachable
// address, port 23 by default, once per box; logged. The same
// address may be declared for SSH and for telnet.
func TestAddTelnetElevated(t *testing.T) {
	b := nouveauBanc(t)
	form := url.Values{"adresse": {" 10.20.30.50 "}}
	if w := b.poster(bruno.ID, false, "/devices/1/connections/telnet", form); w.Code != http.StatusForbidden {
		t.Fatalf("not elevated: %d", w.Code)
	}
	if w := b.poster(lea.ID, true, "/devices/1/connections/telnet", form); w.Code != http.StatusForbidden {
		t.Fatalf("technician without the right: %d", w.Code)
	}
	if _, err := AddTelnet(fr(), b.d, lea, 1, netip.MustParseAddr("10.20.30.50"), 23); !errors.Is(err, ErrInterdit) {
		t.Fatalf("technician: %v", err)
	}
	if _, err := AddTelnet(fr(), b.d, marc, 1, netip.MustParseAddr("10.20.30.50"), 23); !errors.Is(err, ErrInconnue) {
		t.Fatalf("other site: %v", err)
	}
	w := b.poster(bruno.ID, true, "/devices/1/connections/telnet", form)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/1" {
		t.Fatalf("elevated: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	if s := b.texte(`SELECT type || '|' || port || '|' || ajoutee_par FROM connexions_declarees WHERE adresse = '10.20.30.50'`); s != "telnet|23|1" {
		t.Fatalf("row %q", s)
	}
	if s := b.texte(`SELECT acteur || '|' || boitier_id || '|' || detail FROM journal WHERE action = 'connexions.audit.added_telnet'`); s != "Bruno|1|telnet:10.20.30.50 23" {
		t.Fatalf("journal %q", s)
	}
	if d, _ := Declarees(fr(), b.d, 1); !slices.Contains(d, "telnet:10.20.30.50") || slices.Contains(d, "ssh:10.20.30.50") {
		t.Fatalf("declared %v", d)
	}
	if w := b.poster(bruno.ID, true, "/devices/1/connections/telnet", url.Values{"adresse": {"10.20.30.51"}, "port": {"2323"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("port given: %d", w.Code)
	}
	if p := b.texte(`SELECT port FROM connexions_declarees WHERE adresse = '10.20.30.51'`); p != "2323" {
		t.Fatalf("port %s", p)
	}
	ctx := fr()
	if _, err := AddTelnet(ctx, b.d, bruno, 1, netip.MustParseAddr("10.20.30.50"), 2323); !errors.Is(err, ErrDejaDeclaree) {
		t.Fatalf("twice: %v", err)
	}
	if _, err := AjouterSSH(ctx, b.d, bruno, 1, netip.MustParseAddr("10.20.30.50"), 22); err != nil {
		t.Fatalf("SSH on the same address: %v", err)
	}
	for _, a := range []string{"127.0.0.1", "169.254.1.1", "::1"} {
		if _, err := AddTelnet(ctx, b.d, bruno, 1, netip.MustParseAddr(a), 23); !errors.Is(err, ErrAdresse) {
			t.Errorf("address %s: %v", a, err)
		}
	}
	for _, a := range []string{"198.51.100.10", "fd00::1"} {
		if _, err := AddTelnet(ctx, b.d, bruno, 1, netip.MustParseAddr(a), 23); err != nil {
			t.Errorf("address %s: %v", a, err)
		}
	}
	for _, p := range []int{0, 65536} {
		if _, err := AddTelnet(ctx, b.d, bruno, 1, netip.MustParseAddr("10.0.0.5"), p); !errors.Is(err, ErrAdresse) {
			t.Errorf("port %d: %v", p, err)
		}
	}
	for _, f := range []url.Values{{"adresse": {"sw-acces-01"}}, {"adresse": {"10.0.0.5"}, "port": {"telnet"}}} {
		if w := b.poster(bruno.ID, true, "/devices/1/connections/telnet", f); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", f, w.Code)
		}
	}
}

// TestAddTelnetWithSSH: the SSH right (ssh.declare) declares telnet too.
func TestAddTelnetWithSSH(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (2, 'ssh.declare', 2)`); err != nil {
		t.Fatal(err)
	}
	if w := b.poster(lea.ID, true, "/devices/1/connections/telnet", url.Values{"adresse": {"10.20.30.52"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
