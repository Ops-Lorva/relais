package sites

import (
	"regexp"
	"strings"
	"testing"
)

// ligneAcces rend la ligne du compte nom dans l'onglet Accès, vide si
// absente.
func ligneAcces(corps, nom string) string {
	for _, l := range regexp.MustCompile(`(?s)<tr.*?</tr>`).FindAllString(corps, -1) {
		if strings.Contains(l, ">"+nom+"</a>") {
			return l
		}
	}
	return ""
}

// TestAccesParOu : l'onglet Accès dit qui voit le site et par quoi ; un
// compte qui l'a par deux chemins y figure deux fois ; un compte
// désactivé porte sa marque.
func TestAccesParOu(t *testing.T) {
	d, mux := preparer(t)
	preparerGroupes(t, d)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, actif, mdp_hash, cree_le) VALUES
			(5, 'nina@example.test', 'Nina', 'technicien', 0, 1, 'x', 0),
			(6, 'otto@example.test', 'Otto', 'technicien', 0, 0, 'x', 0),
			(7, 'zoe@example.test', 'Zoé', 'technicien', 0, 1, 'x', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (3, 2), (5, 2), (6, 2), (7, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := faire(t, mux, admin, "GET", "/sites/2/access", nil).Body.String()
	for _, m := range []string{`aria-current="page">Accès`, "<th>Accès par</th>", `href="/sites/groups/1">Groupe Région Est</a>`, "Accès direct", "Tous les sites", "désactivé"} {
		if !strings.Contains(b, m) {
			t.Errorf("%q absent", m)
		}
	}
	if n := strings.Count(b, `>Marc</a>`); n != 2 {
		t.Errorf("Marc %d fois, attendu 2 (groupe et direct)", n)
	}
	if l := ligneAcces(b, "Nina"); !strings.Contains(l, "Accès direct") {
		t.Errorf("Nina : %q", l)
	}
	if l := ligneAcces(b, "Otto"); !strings.Contains(l, "désactivé") {
		t.Errorf("Otto : %q", l)
	}
	if strings.Contains(b, "Zoé") {
		t.Error("compte d'un autre site listé")
	}
	// Un technicien voit l'onglet de son site, pas celui d'un autre.
	if w := faire(t, mux, marcNord, "GET", "/sites/2/access", nil); w.Code != 404 {
		t.Errorf("autre site : %d", w.Code)
	}
	if w := faire(t, mux, marcNord, "GET", "/sites/1/access", nil); w.Code != 200 || strings.Contains(w.Body.String(), "/sites/groups/") {
		t.Errorf("technicien : %d", w.Code)
	}
}

// TestAccesAdminEtTousSites : admins et comptes « tous les sites » ont
// accès par « Tous les sites ».
func TestAccesAdminEtTousSites(t *testing.T) {
	d, mux := preparer(t)
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (2, 'lea@example.test', 'Léa', 'technicien', 1, 'x', 0)`); err != nil {
		t.Fatal(err)
	}
	b := faire(t, mux, admin, "GET", "/sites/1/access", nil).Body.String()
	for _, nom := range []string{"Bruno", "Léa"} {
		if l := ligneAcces(b, nom); !strings.Contains(l, "Tous les sites") {
			t.Errorf("%s : %q", nom, l)
		}
	}
}
