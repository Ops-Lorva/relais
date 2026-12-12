package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	reForm   = regexp.MustCompile(`<form\b[^>]*>`)
	reAction = regexp.MustCompile(`\baction="([^"]*)"`)
	reHref   = regexp.MustCompile(`<a\b[^>]*\bhref="([^"]*)"`)
	reWrite  = regexp.MustCompile(`<button\b[^>]*\btype="submit"|\bformaction=|\bform="`)
)

// clientAccountPage says whether chemin is one of the client's own
// account pages, where forms (password, second factor, language) are
// expected.
func clientAccountPage(chemin string) bool {
	for _, p := range []string{"/account/", "/profile/", "/auth/elevate"} {
		if strings.HasPrefix(chemin, p) {
			return true
		}
	}
	return false
}

// Every page a client can open, reached by following its links from its
// home, shows no form, submit button or link outside its allow-list:
// outside its own account pages, the only forms are the logout and the
// lists' filters.
func TestClientPagesReadOnly(t *testing.T) {
	d, envoyer := clientHub(t)
	for _, q := range []string{
		`UPDATE site_equipements SET ports = 4, baie_id = 2, position_u = 10, interfaces = '[{"nom":"vlan10","adresse":"192.168.10.2"}]' WHERE id = 5`,
		`INSERT INTO site_ports (equipement_id, numero, libelle, reseau_id, vers_texte) VALUES (5, 1, 'uplink', 3, 'socket 12')`,
		`INSERT INTO site_equipements (id, site_id, nom, type, ports, baie_id, position_u, slots, cree_le, modifie_le) VALUES
			(7, 10, 'PP-01', 'panneau', 12, 2, 12, '[{"name":"A","ports":12,"medium":"rj45"}]', 1, 1)`,
		`INSERT INTO site_ports (equipement_id, numero, face, libelle, vers_equipement_id, vers_port, vers_face) VALUES (7, 1, 'avant', 'desk 1', 5, 2, 'avant')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	vus := map[string]bool{}
	file := []string{"/sites", "/sites/10", "/sites/11", "/account/security", "/account/preferences"}
	for len(file) > 0 && len(vus) < 300 {
		chemin := file[0]
		file = file[1:]
		if vus[chemin] {
			continue
		}
		vus[chemin] = true
		w := envoyer("GET", chemin, nil, 30)
		if w.Code == http.StatusNotFound {
			t.Errorf("link to %s, outside the client's list", chemin)
			continue
		}
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			continue
		}
		corps := w.Body.String()
		compte := clientAccountPage(chemin)
		for _, f := range reForm.FindAllString(corps, -1) {
			action := ""
			if m := reAction.FindStringSubmatch(f); m != nil {
				action = html.UnescapeString(m[1])
			}
			// A list's instant filter (filtre.js) is a form without action
			// nor method: it sends nothing.
			filtre := strings.Contains(f, `role="search"`) && !strings.Contains(f, "action=") && !strings.Contains(f, "method=")
			if !filtre && action != "/logout" && !(compte && clientAccountPage(action)) {
				t.Errorf("%s: %s", chemin, f)
			}
		}
		if !compte {
			if m := reWrite.FindString(corps); m != "" {
				t.Errorf("%s: write control %s", chemin, m)
			}
		}
		for _, m := range reHref.FindAllStringSubmatch(corps, -1) {
			lien := html.UnescapeString(m[1])
			u, err := url.Parse(lien)
			if err != nil || u.Host != "" || u.Path == "" || !strings.HasPrefix(u.Path, "/") || u.Path == "/logout" {
				continue
			}
			if !vus[u.Path] && (strings.HasPrefix(u.Path, "/sites") || clientAccountPage(u.Path)) {
				file = append(file, u.Path)
			} else if !vus[u.Path] {
				// Any other link is only checked, not followed.
				vus[u.Path] = true
				if w := envoyer("GET", u.Path, nil, 30); w.Code == http.StatusNotFound {
					t.Errorf("%s: link to %s, outside the client's list", chemin, u.Path)
				}
			}
		}
	}
	for _, p := range []string{"/sites/10/equipment/5", "/sites/10/equipment/7", "/sites/10/racks/2", "/sites/10/networks/3", "/sites/10/topology"} {
		if !vus[p] {
			t.Errorf("%s not reached from the client's home", p)
		}
	}
}
