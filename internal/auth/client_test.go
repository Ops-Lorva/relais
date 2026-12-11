package auth

import (
	"context"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// A client account, even if a row somehow carried rights, an admin role
// or "all sites", gets the safe answer from every access helper.
func TestClientHelpers(t *testing.T) {
	tous := app.Droits{}
	for _, s := range droits.Sections {
		for _, d := range s.Droits {
			tous[d] = true
		}
	}
	for _, c := range []*app.Utilisateur{
		{ID: 9, Role: app.RoleClient, Client: true, ClientSites: []int64{10, 11}},
		{ID: 9, Role: "admin", Client: true, TousSites: true, Droits: tous, Sites: []int64{10}, ClientSites: []int64{10, 11}},
	} {
		if !c.IsClient() || c.EstAdmin() {
			t.Errorf("%+v : client %v admin %v", c, c.IsClient(), c.EstAdmin())
		}
		for d := range tous {
			if c.Peut(d) || c.PeutUn(d) {
				t.Errorf("client with right %s", d)
			}
		}
		for _, s := range []*int64{site(10), site(11), site(12), nil} {
			if PeutVoirSite(c, s) || PeutAgir(c, s) {
				t.Errorf("client sees or acts on the boxes of site %v", s)
			}
		}
		if f, args := FiltreBoitiers(c, "b"); f != "1=0" || args != nil {
			t.Errorf("client box filter: %q %v", f, args)
		}
		for s, voit := range map[int64]bool{10: true, 11: true, 12: false} {
			if got := CanReadSiteDoc(c, site(s)); got != voit {
				t.Errorf("client doc of site %d: %v", s, got)
			}
		}
		if CanReadSiteDoc(c, nil) {
			t.Error("client doc without a site")
		}
	}
	// The others read the documentation of the sites they see.
	if !CanReadSiteDoc(limiteA2, site(2)) || CanReadSiteDoc(limiteA2, site(3)) || !CanReadSiteDoc(admin, site(3)) || CanReadSiteDoc(nil, site(2)) {
		t.Error("documentation of a technician's sites")
	}
}

// The allow-list: only the account's security and preferences, and the
// documentation pages of the granted sites, in GET.
func TestClientAllowList(t *testing.T) {
	c := &app.Utilisateur{ID: 9, Role: app.RoleClient, Client: true, ClientSites: []int64{10, 11}}
	cas := []struct {
		methode, chemin string
		ok              bool
	}{
		{"GET", "/sites", true},
		{"GET", "/sites/10/networks", true},
		{"GET", "/sites/10/networks/3", true},
		{"GET", "/sites/11/equipment", true},
		{"GET", "/sites/10/equipment/4", true},
		{"GET", "/sites/10/equipment/4/image/front", true},
		{"GET", "/sites/10/topology", true},
		{"GET", "/sites/10/racks", true},
		{"GET", "/sites/10/racks/2", true},
		{"GET", "/sites/10/racks/2/photos/5", true},
		{"HEAD", "/sites/10/topology", true},
		{"GET", "/account/security", true},
		{"GET", "/profile/security", true},
		{"POST", "/profile/security/totp", true},
		{"POST", "/profile/security/totp/3/confirm", true},
		{"POST", "/profile/password", true},
		{"GET", "/account/preferences", true},
		{"POST", "/profile/language", true},
		{"POST", "/logout", true},
		{"GET", "/auth/elevate", true},
		{"POST", "/auth/elevate", true},

		{"GET", "/sites/12/networks", false},
		{"GET", "/sites/1/networks", false},
		{"GET", "/sites/10", true},
		{"HEAD", "/sites/10", true},
		{"POST", "/sites/10", false},
		{"GET", "/sites/12", false},
		{"GET", "/sites/010", false},
		{"GET", "/sites/10/", false},
		{"GET", "/sites/10/edit", false},
		{"GET", "/sites/10/networks/new", false},
		{"GET", "/sites/10/networks/3/edit", false},
		{"GET", "/sites/10/networks/3/survey/schedule", false},
		{"GET", "/sites/10/equipment/new", false},
		{"GET", "/sites/10/racks/batch", false},
		{"GET", "/sites/10/racks/2/edit", false},
		{"GET", "/sites/10/wifi/1", false},
		{"GET", "/sites/10/export.xlsx", false},
		{"POST", "/sites/10/export.xlsx", false},
		{"GET", "/sites/10/credentials", false},
		{"GET", "/sites/10/files", false},
		{"GET", "/sites/10/access", false},
		{"GET", "/sites/10/profiles", false},
		{"GET", "/sites/groups", false},
		{"GET", "/sites/search", false},
		{"POST", "/sites/10/networks/new", false},
		{"POST", "/sites/10/networks/3", false},
		{"POST", "/sites/10/equipment/4", false},
		{"POST", "/sites/10/racks/2/photos", false},
		{"GET", "/sites/10/networks/03", true},
		{"GET", "/sites/010/networks", false},
		{"GET", "/sites/10/networks/3/../../../devices", false},
		{"GET", "/", false},
		{"GET", "/devices", false},
		{"GET", "/devices/1", false},
		{"GET", "/devices/1/terminal", false},
		{"GET", "/ws/terminal", false},
		{"GET", "/ws/web", false},
		{"GET", "/scripts", false},
		{"GET", "/library", false},
		{"GET", "/sessions", false},
		{"GET", "/audit", false},
		{"GET", "/activity/requests", false},
		{"GET", "/settings/users", false},
		{"GET", "/settings/devices", false},
		{"GET", "/account/field", false},
		{"GET", "/profile/ssh-config", false},
		{"GET", "/profile/notifications", false},
		{"POST", "/profile/keys", false},
		{"POST", "/profile/pin", false},
		{"POST", "/profile/api-keys", false},
		{"POST", "/profile/ssh-config/token", false},
		{"GET", "/credentials", false},
		{"GET", "/a/route/added/later", false},
	}
	for _, x := range cas {
		if got := clientAutorise(c, x.methode, x.chemin); got != x.ok {
			t.Errorf("%s %s : %v", x.methode, x.chemin, got)
		}
	}
}

// UtilisateurActif loads a client account as a client: its granted
// sites, no right, no group, and not the default site.
func TestUtilisateurActifClient(t *testing.T) {
	d := apptest.Deps(t)
	apptest.SiteParDefaut(t, d.DB, 1, "Bureau")
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (10, 'Site A'), (11, 'Site B'), (12, 'Site C')`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le, client) VALUES (9, 'client@example.test', 'Client', 'technicien', 0, 'x', 1, 1)`,
		`INSERT INTO client_sites (user_id, site_id, granted_at) VALUES (9, 10, 1), (9, 11, 1), (9, 12, 1)`,
		`UPDATE client_sites SET revoked_at = 2 WHERE site_id = 12`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	u, _, err := UtilisateurActif(context.Background(), d, 9)
	if err != nil || u == nil {
		t.Fatal(u, err)
	}
	if !u.IsClient() || u.Role != app.RoleClient || len(u.Droits) != 0 || u.TousSites || len(u.Sites) != 0 {
		t.Errorf("client loaded as %+v", u)
	}
	if len(u.ClientSites) != 2 || u.ClientSites[0] != 10 || u.ClientSites[1] != 11 {
		t.Errorf("client sites: %v", u.ClientSites)
	}
	// The default site is not visible through sites_visibles.
	var n int
	if err := d.DB.QueryRow(`SELECT COUNT(*) FROM sites_visibles WHERE utilisateur_id = 9`).Scan(&n); err != nil || n != 0 {
		t.Errorf("client in sites_visibles: %d %v", n, err)
	}
	var droitsClient string
	if err := d.DB.QueryRow(`SELECT droits FROM utilisateur_droits WHERE utilisateur_id = 9`).Scan(&droitsClient); err != nil || droitsClient != "" {
		t.Errorf("client rights: %q %v", droitsClient, err)
	}
	// The schema refuses to turn it into a technician, an admin, or to give
	// it a group, a direct site or a site group.
	for _, q := range []string{
		`UPDATE utilisateurs SET client = 0 WHERE id = 9`,
		`UPDATE utilisateurs SET role = 'admin' WHERE id = 9`,
		`UPDATE utilisateurs SET tous_sites = 1 WHERE id = 9`,
		`UPDATE utilisateurs SET groupe_droits_id = 2 WHERE id = 9`,
		`UPDATE utilisateurs SET pin_empreinte = x'01' WHERE id = 9`,
		`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (9, 'IA', 'h', 1)`,
		`INSERT INTO cles_ssh (utilisateur_id, nom) VALUES (9, 'portable')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (9, 10)`,
		`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (5, 'G', 1)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (9, 5, 1)`,
	} {
		_, err := d.DB.Exec(q)
		if err == nil && q != `INSERT INTO groupes_sites (id, nom, cree_le) VALUES (5, 'G', 1)` {
			t.Errorf("accepted: %s", q)
		}
	}
	// A technician cannot be given client sites, nor become a client.
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (8, 'tech@example.test', 'Tech', 'technicien', 0, 'x', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO client_sites (user_id, site_id, granted_at) VALUES (8, 10, 1)`,
		`UPDATE utilisateurs SET client = 1 WHERE id = 8`,
	} {
		if _, err := d.DB.Exec(q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
}
