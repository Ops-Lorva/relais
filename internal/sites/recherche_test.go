package sites

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// preparerRecherche ajoute 20 magasins (sites 11 à 30) et le groupe
// Région Est (magasins 01 à 05) au jeu de preparer.
func preparerRecherche(t *testing.T, d *app.Deps) {
	t.Helper()
	for i := 1; i <= 20; i++ {
		if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (?, ?, 0)`, 10+i, fmt.Sprintf("Magasin %02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.DB.Exec(`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (1, 'Région Est', 0)`); err != nil {
		t.Fatal(err)
	}
	for s := 11; s <= 15; s++ {
		if _, err := d.DB.Exec(`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, ?, 0)`, s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRechercheAdminSeul(t *testing.T) {
	d, mux := preparer(t)
	preparerRecherche(t, d)
	for _, u := range []*app.Utilisateur{lea, marcNord} {
		if w := faire(t, mux, u, "GET", "/sites/search?q=mag", nil); w.Code != 403 {
			t.Errorf("%s : code %d", u.Nom, w.Code)
		}
	}
	w := faire(t, mux, admin, "GET", "/sites/search?nom=acces&types=gs&q=mag", nil)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("code %d, %q", w.Code, w.Header().Get("Content-Type"))
	}
	b := w.Body.String()
	// Fragment seul : ni gabarit de base, ni rail.
	if strings.Contains(b, "<html") || strings.Contains(b, "class=\"rail\"") {
		t.Errorf("page entière : %s", b)
	}
	for _, m := range []string{"Magasin 01", "Magasin 08", "+ 12", `value="acces:+s11"`} {
		if !strings.Contains(b, m) {
			t.Errorf("%q absent : %s", m, b)
		}
	}
	if strings.Contains(b, "Magasin 09") {
		t.Errorf("plus de 8 sites : %s", b)
	}
}

func TestRechercheLimite8(t *testing.T) {
	d, mux := preparer(t)
	preparerRecherche(t, d)
	b := faire(t, mux, admin, "GET", "/sites/search?nom=acces&q=", nil).Body.String()
	// Groupes puis sites, 8 sites au plus.
	if strings.Index(b, "Région Est") > strings.Index(b, "Cabinet Est") {
		t.Errorf("groupe après les sites : %s", b)
	}
	if n := strings.Count(b, ":+s"); n != 8 {
		t.Errorf("%d sites proposés", n)
	}
}

func TestRechercheVia(t *testing.T) {
	d, mux := preparer(t)
	preparerRecherche(t, d)
	b := faire(t, mux, admin, "GET", "/sites/search?nom=acces&q=magasin&deja=g1,s16", nil).Body.String()
	if !strings.Contains(b, "Magasin 01<span class=\"muted\">via Région Est</span>") {
		t.Errorf("via absent : %s", b)
	}
	if strings.Contains(b, "acces:+s11") || strings.Contains(b, "acces:+s16") || strings.Contains(b, "acces:+g1") {
		t.Errorf("élément déjà couvert ou choisi proposé : %s", b)
	}
}

func TestRechercheCorps(t *testing.T) {
	d, mux := preparer(t)
	preparerRecherche(t, d)
	// Ajouter le groupe retire les sites directs qu'il couvre ; le compte suit.
	b := faire(t, mux, admin, "GET", "/sites/search?vue=corps&nom=acces&types=gs&deja=s11,s16&a=%2Bg1", nil).Body.String()
	for _, m := range []string{`name="acces.g" value="1"`, `name="acces.s" value="16"`, "<b>6</b> sites couverts", "1 groupe", `value="acces:-g1"`} {
		if !strings.Contains(b, m) {
			t.Errorf("%q absent : %s", m, b)
		}
	}
	if strings.Contains(b, `name="acces.s" value="11"`) {
		t.Errorf("site couvert gardé en direct : %s", b)
	}
	// Types g : compte de groupes seulement.
	b = faire(t, mux, admin, "GET", "/sites/search?vue=corps&nom=groupes&types=g&deja=g1", nil).Body.String()
	if !strings.Contains(b, "1 groupe") || strings.Contains(b, "couvert") || !strings.Contains(b, "Ajouter à un groupe") {
		t.Errorf("types g : %s", b)
	}
}

func TestRechercheInjection(t *testing.T) {
	d, mux := preparer(t)
	preparerRecherche(t, d)
	for _, charge := range []string{`"><img src=x onerror=alert(1)>`, `'><svg onload=alert(1)>`, `javascript:alert(1)`} {
		for _, p := range []string{"q", "nom", "types", "deja", "a"} {
			v := url.Values{"vue": {"corps"}, p: {charge}}
			for _, vue := range []string{"corps", ""} {
				v.Set("vue", vue)
				w := faire(t, mux, admin, "GET", "/sites/search?"+v.Encode(), nil)
				b := w.Body.String()
				if w.Code != 200 || strings.Contains(b, "<img") || strings.Contains(b, "<svg onload") || strings.Contains(b, `"javascript:`) {
					t.Errorf("%s=%q (%s) : code %d, %s", p, charge, vue, w.Code, b)
				}
			}
		}
	}
	// Un nom de site hostile ressort échappé.
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (99, '<img src=x onerror=alert(1)>', 0)`); err != nil {
		t.Fatal(err)
	}
	if b := faire(t, mux, admin, "GET", "/sites/search?q=img", nil).Body.String(); strings.Contains(b, "<img") || !strings.Contains(b, "&lt;img") {
		t.Errorf("nom de site : %s", b)
	}
}

func TestRecherche600(t *testing.T) {
	d, mux := preparer(t)
	for i := 1; i <= 600; i++ {
		if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (?, ?, 0)`, 100+i, fmt.Sprintf("Agence %03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	var deja []string
	for i := 1; i <= 300; i++ {
		deja = append(deja, fmt.Sprintf("s%d", 100+i))
	}
	debut := time.Now()
	w := faire(t, mux, admin, "GET", "/sites/search?nom=acces&q=agence&deja="+strings.Join(deja, ","), nil)
	duree := time.Since(debut)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "+ 292") {
		t.Fatalf("code %d : %s", w.Code, w.Body.String())
	}
	t.Logf("recherche sur 600 sites, 300 déjà choisis : %v", duree)
	if duree > time.Second {
		t.Errorf("trop lent : %v", duree)
	}
}
