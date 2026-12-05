package selecteur

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// preparer : 20 sites « Magasin 01 » à « Magasin 20 », 3 sites « Agence »,
// groupes Région Est (Magasin 01 à 05), Agences (les trois agences) et
// Ancien (archivé, Magasin 06).
func preparer(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	for i := 1; i <= 20; i++ {
		exec(t, d, `INSERT INTO sites (id, nom, cree_le) VALUES (?, ?, 0)`, i, fmt.Sprintf("Magasin %02d", i))
	}
	for i := 21; i <= 23; i++ {
		exec(t, d, `INSERT INTO sites (id, nom, cree_le) VALUES (?, ?, 0)`, i, fmt.Sprintf("Agence %d", i-20))
	}
	exec(t, d, `INSERT INTO groupes_sites (id, nom, cree_le) VALUES (1, 'Région Est', 0), (2, 'Agences', 0)`)
	exec(t, d, `INSERT INTO groupes_sites (id, nom, cree_le, retire_le) VALUES (3, 'Ancien', 0, 1)`)
	for s := 1; s <= 5; s++ {
		exec(t, d, `INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, ?, 0)`, s)
	}
	for s := 21; s <= 23; s++ {
		exec(t, d, `INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (2, ?, 0)`, s)
	}
	// Un site sorti du groupe ne compte plus.
	exec(t, d, `INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le, retire_le) VALUES (1, 7, 0, 1)`)
	exec(t, d, `INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (3, 6, 0)`)
	return d
}

func exec(t *testing.T, d *app.Deps, q string, args ...any) {
	t.Helper()
	if _, err := d.DB.Exec(q, args...); err != nil {
		t.Fatalf("%s : %v", q, err)
	}
}

func noms(l []Resultat) []string {
	var n []string
	for _, r := range l {
		n = append(n, r.Nom)
	}
	return n
}

func TestRechercheLimite8(t *testing.T) {
	d := preparer(t)
	l, reste, err := Chercher(context.Background(), d, "gs", "mag", Selection{})
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != Limite || reste != 12 {
		t.Fatalf("%d résultats, reste %d : %v", len(l), reste, noms(l))
	}
	if l[0].Nom != "Magasin 01" || l[7].Nom != "Magasin 08" {
		t.Errorf("ordre : %v", noms(l))
	}
	// Groupes d'abord, puis sites ; un groupe archivé n'est jamais proposé.
	l, _, err = Chercher(context.Background(), d, "gs", "", Selection{})
	if err != nil {
		t.Fatal(err)
	}
	if !l[0].Groupe || l[0].Nom != "Agences" || !l[1].Groupe || l[1].Nom != "Région Est" || l[2].Groupe {
		t.Errorf("groupes d'abord : %+v", l[:3])
	}
	if l[0].Sites != 3 || l[1].Sites != 5 {
		t.Errorf("sites des groupes : %d, %d", l[0].Sites, l[1].Sites)
	}
	if slices.Contains(noms(l), "Ancien") {
		t.Error("groupe archivé proposé")
	}
	// Types : g seuls, s seuls.
	l, _, _ = Chercher(context.Background(), d, "g", "", Selection{})
	if len(l) != 2 {
		t.Errorf("types g : %v", noms(l))
	}
	l, _, _ = Chercher(context.Background(), d, "s", "agence", Selection{})
	if len(l) != 3 || l[0].Groupe {
		t.Errorf("types s : %v", noms(l))
	}
	// Recherche sans tenir compte de la casse, accents compris.
	l, _, _ = Chercher(context.Background(), d, "g", "RÉGION", Selection{})
	if len(l) != 1 {
		t.Errorf("casse : %v", noms(l))
	}
}

func TestRechercheVia(t *testing.T) {
	d := preparer(t)
	l, reste, err := Chercher(context.Background(), d, "gs", "magasin 0", Selection{Groupes: []int64{1}, Sites: []int64{8}})
	if err != nil {
		t.Fatal(err)
	}
	// Magasin 01 à 09 sauf 08 (déjà choisi) : 8 résultats, rien en reste ;
	// le groupe choisi n'est plus proposé.
	if len(l) != 8 || reste != 0 {
		t.Fatalf("%d résultats, reste %d : %v", len(l), reste, noms(l))
	}
	for _, r := range l {
		switch {
		case r.Groupe:
			t.Errorf("groupe déjà choisi proposé : %s", r.Nom)
		case r.ID == 8:
			t.Error("site déjà choisi proposé")
		case r.ID <= 5 && r.Via != "Région Est":
			t.Errorf("%s : via %q", r.Nom, r.Via)
		case r.ID > 5 && r.Via != "":
			t.Errorf("%s : via %q (site sorti du groupe ?)", r.Nom, r.Via)
		}
	}
}

func TestCouverts(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	for _, c := range []struct {
		sel  Selection
		want int
	}{
		{Selection{}, 0},
		{Selection{Sites: []int64{1, 2, 9}}, 3},
		{Selection{Groupes: []int64{1}}, 5},
		{Selection{Groupes: []int64{1, 2}, Sites: []int64{1, 9}}, 9},
		{Selection{Groupes: []int64{3}}, 0}, // archivé
	} {
		n, err := Couverts(ctx, d, c.sel)
		if err != nil {
			t.Fatal(err)
		}
		if n != c.want {
			t.Errorf("%+v : %d, attendu %d", c.sel, n, c.want)
		}
	}
}

func TestCouverts600(t *testing.T) {
	d := apptest.Deps(t)
	ctx := context.Background()
	var sel Selection
	for i := 1; i <= 600; i++ {
		exec(t, d, `INSERT INTO sites (id, nom, cree_le) VALUES (?, ?, 0)`, i, fmt.Sprintf("Site %03d", i))
		sel.Sites = append(sel.Sites, int64(i))
	}
	n, err := Couverts(ctx, d, sel)
	if err != nil || n != 600 {
		t.Fatalf("%d, %v", n, err)
	}
	l, reste, err := Chercher(ctx, d, "s", "site", Selection{})
	if err != nil || len(l) != Limite || reste != 592 {
		t.Fatalf("%d résultats, reste %d, %v", len(l), reste, err)
	}
}

func TestAppliquer(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	sel := Selection{Sites: []int64{2, 9}}
	// Ajouter un groupe retire de la liste directe les sites qu'il couvre.
	sel, err := Appliquer(ctx, d, sel, "+g1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sel.Groupes, []int64{1}) || !slices.Equal(sel.Sites, []int64{9}) {
		t.Errorf("après +g1 : %+v", sel)
	}
	sel, _ = Appliquer(ctx, d, sel, "+s12")
	sel, _ = Appliquer(ctx, d, sel, "+s12")
	if !slices.Equal(sel.Sites, []int64{9, 12}) {
		t.Errorf("après +s12 deux fois : %+v", sel)
	}
	// Un site couvert par un groupe choisi ne s'ajoute pas.
	sel, _ = Appliquer(ctx, d, sel, "+s3")
	if slices.Contains(sel.Sites, 3) {
		t.Errorf("site couvert ajouté : %+v", sel)
	}
	sel, _ = Appliquer(ctx, d, sel, "-s9")
	sel, _ = Appliquer(ctx, d, sel, "-g1")
	if len(sel.Groupes) != 0 || !slices.Equal(sel.Sites, []int64{12}) {
		t.Errorf("après retraits : %+v", sel)
	}
	for _, a := range []string{"", "?", "+x1", "+g", "+gabc", "*s1", "+g99", "+s99", "+g3"} {
		s2, err := Appliquer(ctx, d, sel, a)
		if err != nil || !slices.Equal(s2.Sites, sel.Sites) || len(s2.Groupes) != 0 {
			t.Errorf("%q : %+v, %v", a, s2, err)
		}
	}
}

func TestLire(t *testing.T) {
	f := url.Values{"acces.g": {"2", "x", "2"}, "acces.s": {"5", "-1", "7"}, "acces.q": {" mag "}, "pk": {"acces:+s9"}}
	r := httptest.NewRequest("POST", "/", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sel, action, q := Lire(r, "acces")
	if !slices.Equal(sel.Groupes, []int64{2}) || !slices.Equal(sel.Sites, []int64{5, 7}) || action != "+s9" || q != "mag" {
		t.Errorf("%+v %q %q", sel, action, q)
	}
	// Une action d'un autre sélecteur ne vise pas celui-ci.
	if _, action, _ := Lire(r, "autre"); action != "" {
		t.Errorf("action d'un autre sélecteur : %q", action)
	}
}

func TestDeja(t *testing.T) {
	sel := Selection{Groupes: []int64{1, 4}, Sites: []int64{7}}
	if sel.Deja() != "g1,g4,s7" {
		t.Errorf("%q", sel.Deja())
	}
	if got := LireDeja("g1,g4,s7,zz,s-2,g1"); !slices.Equal(got.Groupes, []int64{1, 4}) || !slices.Equal(got.Sites, []int64{7}) {
		t.Errorf("%+v", got)
	}
}

func TestConstruire(t *testing.T) {
	d := preparer(t)
	s, err := Construire(context.Background(), d, "acces", "gs", Selection{Groupes: []int64{1, 3, 99}, Sites: []int64{9, 99}})
	if err != nil {
		t.Fatal(err)
	}
	// Groupe archivé et inconnus écartés.
	if len(s.Groupes) != 1 || s.Groupes[0].Nom != "Région Est" || s.Groupes[0].Sites != 5 {
		t.Errorf("groupes : %+v", s.Groupes)
	}
	if len(s.Sites) != 1 || s.Sites[0].Nom != "Magasin 09" {
		t.Errorf("sites : %+v", s.Sites)
	}
	if s.Couverts != 6 || s.Nom != "acces" || s.Types != "gs" {
		t.Errorf("%+v", s)
	}
	if s, _ := Construire(context.Background(), d, "x", "zz", Selection{}); s.Types != "gs" {
		t.Errorf("types inconnus : %q", s.Types)
	}
	if got := s.Selection(); !slices.Equal(got.Groupes, []int64{1}) || !slices.Equal(got.Sites, []int64{9}) {
		t.Errorf("Selection : %+v", got)
	}
}

// TestSiteParDefautSelonLeSelecteur : le site par défaut (Bureau) n'est
// jamais proposé ni ajouté dans l'accès des utilisateurs (« gs », ouvert à
// tous) ; une cible de publication (« gsd ») le propose et le retient.
func TestSiteParDefautSelonLeSelecteur(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	apptest.SiteParDefaut(t, d.DB, 30, "Bureau")
	for _, c := range []struct {
		types string
		oui   bool
	}{{"gs", false}, {"s", false}, {"gsd", true}} {
		l, _, err := Chercher(ctx, d, c.types, "bur", Selection{})
		if err != nil {
			t.Fatal(err)
		}
		if propose := len(l) == 1 && l[0].ID == 30; propose != c.oui {
			t.Errorf("%s : propositions %+v", c.types, l)
		}
		sel, err := AppliquerTypes(ctx, d, c.types, Selection{}, "+s30")
		if err != nil {
			t.Fatal(err)
		}
		if retenu := slices.Contains(sel.Sites, 30); retenu != c.oui {
			t.Errorf("%s : sélection %+v", c.types, sel)
		}
	}
	if s, _ := Construire(ctx, d, "cible", "gsd", Selection{}); s.Types != "gsd" || !s.AvecSites() || !s.AvecGroupes() {
		t.Errorf("types %q", s.Types)
	}
}
