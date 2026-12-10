package boitiers

import (
	"strings"
	"testing"
)

// TestConnectionAccessForm: for whoever declares addresses, each declared
// address has an AI access form under elevation (platform, credential of
// the box's scope), the platform deduced from the equipment record only
// pre-selected; the add forms carry the same fields; the platform and
// the credential set are shown.
func TestConnectionAccessForm(t *testing.T) {
	d, mux := parc(t)
	enLigne(d, 4)
	for _, q := range []string{
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (4, 'ssh', '192.0.2.10', 22, 1)`,
		`INSERT INTO site_equipements (site_id, nom, type, marque, modele, adresse, cree_le, modifie_le) VALUES (1, 'sw-core', 'switch', 'Cisco', 'C9200L', '192.0.2.10', 1, 1)`,
		`INSERT INTO identifiants (id, nom, portee, site_id, cree_par, cree_le, modifie_le) VALUES (7, 'Switchs Nord', 'site', 1, 1, 0, 0), (8, 'Est', 'site', 2, 1, 0, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	html := faire(t, mux, admin, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{
		`action="/devices/4/connections/ssh:192.0.2.10/access" data-elevation`, `<option value="ios" selected>`, `<option value="7">Switchs Nord</option>`,
		"Accès de l&#39;IA", "aucune plateforme", "aucun identifiant", `name="platform"`, `name="credential_id"`,
	} {
		if !strings.Contains(html, m) {
			t.Errorf("page without %q", m)
		}
	}
	if strings.Contains(html, ">Est</option>") {
		t.Error("credential of another site offered")
	}
	if strings.Count(html, `name="platform"`) != 3 {
		t.Errorf("%d platform fields, want 3 (the connection, the two add forms)", strings.Count(html, `name="platform"`))
	}
	if strings.Contains(html, "devices.conn") {
		t.Errorf("untranslated key:\n%s", html)
	}
	d.DB.Exec(`UPDATE connexions_declarees SET platform = 'nxos', credential_id = 7`)
	html = faire(t, mux, admin, "GET", "/devices/4", nil).Body.String()
	for _, m := range []string{`<option value="nxos" selected>`, `<option value="7" selected>Switchs Nord</option>`, "NX-OS · Switchs Nord"} {
		if !strings.Contains(html, m) {
			t.Errorf("set: page without %q", m)
		}
	}
}
