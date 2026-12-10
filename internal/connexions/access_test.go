package connexions

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
)

// credentialsForAccess: credential 1 of site 1, 2 of site 2.
func credentialsForAccess(b *banc) {
	b.t.Helper()
	for _, q := range []string{
		`INSERT INTO identifiants (id, nom, portee, site_id, cree_par, cree_le, modifie_le) VALUES (1, 'Accès Nord', 'site', 1, 1, 0, 0), (2, 'Accès Sud', 'site', 2, 1, 0, 0)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			b.t.Fatalf("%s: %v", q, err)
		}
	}
}

// TestSetCommandAccess: a person who declares addresses sets the platform
// of a declared connection and attaches a credential of the box's scope
// to it; journaled; nothing else (console, unknown platform, another
// site's credential, without the right) is accepted.
func TestSetCommandAccess(t *testing.T) {
	b := nouveauBanc(t)
	credentialsForAccess(b)
	ctx := fr()
	if err := SetCommandAccess(ctx, b.d, bruno, 1, "ssh:192.0.2.10", "ios", 1); err != nil {
		t.Fatal(err)
	}
	l, err := DeclaredAccess(ctx, b.d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(l, DeclaredConnection{Value: "ssh:192.0.2.10", Platform: "ios", CredentialID: 1}) ||
		!slices.Contains(l, DeclaredConnection{Value: "telnet:192.0.2.11"}) {
		t.Fatalf("declared %+v", l)
	}
	if s := b.texte(`SELECT acteur || '|' || boitier_id || '|' || detail FROM journal WHERE action = 'connexions.audit.command_access'`); s != "Bruno|1|ssh:192.0.2.10 ios Accès Nord" {
		t.Fatalf("journal %q", s)
	}
	cs, _ := Liste(ctx, b.d, 1)
	i := slices.IndexFunc(cs, func(c Connexion) bool { return c.Valeur == "ssh:192.0.2.10" })
	if i < 0 || cs[i].Platform != "ios" || cs[i].CredentialID != 1 {
		t.Fatalf("list %+v", cs)
	}
	for _, c := range []struct {
		user       int64
		value, p   string
		credential int64
		want       error
	}{
		{bruno.ID, "ssh:192.0.2.10", "vyos", 1, ErrPlatform},
		{bruno.ID, "ssh:192.0.2.10", "ios", 2, ErrCredential},
		{bruno.ID, "ssh:192.0.2.10", "ios", 99, ErrCredential},
		{bruno.ID, "console:console1", "ios", 1, ErrInconnue},
		{bruno.ID, "ssh:192.0.2.20", "ios", 1, ErrInconnue},
		{lea.ID, "ssh:192.0.2.10", "nxos", 1, ErrInterdit},
		{marc.ID, "ssh:192.0.2.10", "nxos", 1, ErrInconnue},
	} {
		u := map[int64]*app.Utilisateur{bruno.ID: bruno, lea.ID: lea, marc.ID: marc}[c.user]
		if err := SetCommandAccess(ctx, b.d, u, 1, c.value, c.p, c.credential); !errors.Is(err, c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if err := SetCommandAccess(ctx, b.d, bruno, 1, "ssh:192.0.2.10", "", 0); err != nil {
		t.Fatal(err)
	}
	if l, _ := DeclaredAccess(ctx, b.d, 1); !slices.Contains(l, DeclaredConnection{Value: "ssh:192.0.2.10"}) {
		t.Fatalf("cleared %+v", l)
	}
}

// TestCommandAccessPages: setting the access of a connection, or declaring
// one with its platform and credential, needs an elevation; a refused
// platform or credential declares nothing.
func TestCommandAccessPages(t *testing.T) {
	b := nouveauBanc(t)
	credentialsForAccess(b)
	path := "/devices/1/connections/ssh:192.0.2.10/access"
	form := url.Values{"platform": {"aos-cx"}, "credential_id": {"1"}}
	if w := b.poster(bruno.ID, false, path, form); w.Code != http.StatusForbidden {
		t.Fatalf("without elevation: %d", w.Code)
	}
	if w := b.poster(bruno.ID, true, path, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/1" {
		t.Fatalf("elevated: %d %s", w.Code, w.Body)
	}
	if s := b.texte(`SELECT platform || '|' || IFNULL(credential_id, 0) FROM connexions_declarees WHERE adresse = '192.0.2.10'`); s != "aos-cx|1" {
		t.Fatalf("row %q", s)
	}
	if w := b.poster(bruno.ID, true, path, url.Values{"platform": {"vyos"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown platform: %d", w.Code)
	}
	add := url.Values{"adresse": {"10.20.30.40"}, "platform": {"nxos"}, "credential_id": {"1"}}
	if w := b.poster(bruno.ID, true, "/devices/1/connections/ssh", add); w.Code != http.StatusSeeOther {
		t.Fatalf("declare: %d %s", w.Code, w.Body)
	}
	if s := b.texte(`SELECT platform || '|' || IFNULL(credential_id, 0) FROM connexions_declarees WHERE adresse = '10.20.30.40'`); s != "nxos|1" {
		t.Fatalf("declared row %q", s)
	}
	for _, f := range []url.Values{
		{"adresse": {"10.20.30.41"}, "platform": {"vyos"}},
		{"adresse": {"10.20.30.41"}, "platform": {"ios"}, "credential_id": {"2"}},
	} {
		if w := b.poster(bruno.ID, true, "/devices/1/connections/telnet", f); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", f, w.Code)
		}
	}
	if n := b.texte(`SELECT COUNT(*) FROM connexions_declarees WHERE adresse = '10.20.30.41'`); n != "0" {
		t.Fatalf("declared with a refused access: %s", n)
	}
}
