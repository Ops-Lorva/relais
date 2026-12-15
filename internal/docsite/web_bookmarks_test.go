package docsite

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestWebBookmarks: a site's bookmarks are written by whoever documents
// the site, in the canonical form of an opening (http or https, private
// literal address), read by whoever sees it; another site's are out of
// reach; each change is journaled.
func TestWebBookmarks(t *testing.T) {
	d, envoyer := hub(t)
	ajouter := func(qui, site, name, address string) *http.Response {
		w := envoyer("POST", "/sites/"+site+"/web-bookmarks", url.Values{"name": {name}, "url": {address}}, qui)
		return w.Result()
	}
	r := ajouter("marc", "1", "  Pare-feu  ", "https://192.168.1.1:443/ui/")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("Marc adds: %d", r.StatusCode)
	}
	var b WebBookmark
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b.ID == 0 || b.Name != "Pare-feu" || b.URL != "https://192.168.1.1/ui/" {
		t.Fatalf("%+v %v", b, err)
	}
	// Without a name, the address names it.
	ajouter("bruno", "1", "", "192.168.1.20:8080")
	l, err := WebBookmarks(context.Background(), d, 1)
	if err != nil || len(l) != 2 || l[0].Name != "192.168.1.20:8080" || l[0].URL != "http://192.168.1.20:8080/" || l[1].Name != "Pare-feu" {
		t.Fatalf("%+v %v", l, err)
	}
	for what, address := range map[string]string{
		"public":     "https://example.com/",
		"name":       "http://router.local/",
		"scheme":     "ftp://192.168.1.1/",
		"loopback":   "http://127.0.0.1/",
		"javascript": "javascript:alert(1)",
		"long":       "http://192.168.1.1/" + strings.Repeat("a", 2100),
	} {
		if r := ajouter("marc", "1", "x", address); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d", what, r.StatusCode)
		}
	}
	if r := ajouter("marc", "1", strings.Repeat("n", 101), "192.168.1.30"); r.StatusCode != http.StatusBadRequest {
		t.Errorf("long name: %d", r.StatusCode)
	}
	// Zoé reads the site but does not document it; Marc does not see site 2.
	if r := ajouter("zoe", "1", "x", "192.168.1.31"); r.StatusCode != http.StatusForbidden {
		t.Errorf("Zoé: %d", r.StatusCode)
	}
	if r := ajouter("marc", "2", "x", "192.168.1.31"); r.StatusCode != http.StatusNotFound {
		t.Errorf("another site: %d", r.StatusCode)
	}
	if w := envoyer("POST", "/sites/2/web-bookmarks/1/retire", url.Values{}, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("retire on another site: %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/web-bookmarks/1/retire", url.Values{}, "zoe"); w.Code != http.StatusForbidden {
		t.Errorf("Zoé retires: %d", w.Code)
	}
	// Bruno's bookmark of site 1 cannot be retired through site 2.
	ajouter("bruno", "2", "Est", "10.2.0.1")
	if w := envoyer("POST", "/sites/2/web-bookmarks/1/retire", url.Values{}, "bruno"); w.Code != http.StatusNotFound {
		t.Errorf("bookmark of site 1 through site 2: %d", w.Code)
	}
	if w := envoyer("POST", "/sites/1/web-bookmarks/1/retire", url.Values{}, "marc"); w.Code != http.StatusOK {
		t.Errorf("Marc retires: %d", w.Code)
	}
	if l, _ := WebBookmarks(context.Background(), d, 1); len(l) != 1 || l[0].Name != "192.168.1.20:8080" {
		t.Errorf("after retire: %+v", l)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_web_bookmarks WHERE retired_at IS NOT NULL`); n != 1 {
		t.Errorf("%d retired rows", n)
	}
	for action, want := range map[string]int{"journal.site_web_bookmark_added": 3, "journal.site_web_bookmark_retired": 1} {
		if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = ?`, action); n != want {
			t.Errorf("%s: %d", action, n)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.site_web_bookmark_added' AND detail = 'Pare-feu · Clinique Nord · https://192.168.1.1/ui/'`); n != 1 {
		t.Error("journal detail")
	}
}

// TestWebBookmarksLimit: a site holds at most MaxWebBookmarks.
func TestWebBookmarksLimit(t *testing.T) {
	d, envoyer := hub(t)
	for i := 0; i < MaxWebBookmarks; i++ {
		if _, err := d.DB.Exec(`INSERT INTO site_web_bookmarks (site_id, name, url, created_at) VALUES (1, 'x', 'http://10.0.0.1/', 1)`); err != nil {
			t.Fatal(err)
		}
	}
	if w := envoyer("POST", "/sites/1/web-bookmarks", url.Values{"url": {"10.0.0.2"}}, "marc"); w.Code != http.StatusBadRequest {
		t.Errorf("over the limit: %d", w.Code)
	}
}

// TestWebSuggestions: the web addresses of the site's device sheets,
// offered without being stored, by device name.
func TestWebSuggestions(t *testing.T) {
	d, _ := hub(t)
	for _, q := range []string{
		`INSERT INTO site_equipements (site_id, nom, type, adresse, interfaces, cree_le, modifie_le) VALUES
			(1, 'Pare-feu', 'pare-feu', '192.168.1.1', '[{"nom":"WAN","adresse":"192.168.100.2"}]', 1, 1),
			(1, 'Imprimante', 'autre', '', '', 1, 1),
			(1, 'Doublon', 'autre', '192.168.1.1', '', 1, 1),
			(2, 'Est', 'switch', '10.2.0.2', '', 1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	l, err := WebSuggestions(context.Background(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	// By device name; an address already offered is not offered again.
	want := []WebBookmark{{Name: "Doublon", URL: "http://192.168.1.1/"}, {Name: "Pare-feu · WAN", URL: "http://192.168.100.2/"}}
	if len(l) != len(want) {
		t.Fatalf("%+v", l)
	}
	for i := range want {
		if l[i] != want[i] {
			t.Errorf("%d: %+v", i, l[i])
		}
	}
}

// TestWebBookmarksExport: the bookmarks go into the workbook with the
// devices, for an account with the Web tab's right (web.ouvrir) only.
func TestWebBookmarksExport(t *testing.T) {
	_, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/web-bookmarks", url.Values{"name": {"Enregistreur"}, "url": {"https://192.168.1.50/"}}, "marc"); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	c := lireClasseur(t, envoyer("GET", "/sites/1/export.xlsx", nil, "marc").Body.Bytes())
	for _, m := range []string{`<sheet name="Favoris web"`, `>Enregistreur<`, `>https://192.168.1.50/<`} {
		if !strings.Contains(c, m) {
			t.Errorf("workbook without %q", m)
		}
	}
	c = lireClasseur(t, envoyer("GET", "/sites/1/export.xlsx", nil, "zoe").Body.Bytes())
	for _, m := range []string{`<sheet name="Favoris web"`, `>https://192.168.1.50/<`} {
		if strings.Contains(c, m) {
			t.Errorf("workbook without web.ouvrir with %q", m)
		}
	}
}

// TestWebBookmarkNames: a name with a line break, a control character or
// a bidirectional mark is refused, and said so; a long one is said long.
func TestWebBookmarkNames(t *testing.T) {
	_, envoyer := hub(t)
	erreur := func(name string) (int, string) {
		w := envoyer("POST", "/sites/1/web-bookmarks", url.Values{"name": {name}, "url": {"192.168.1.40"}}, "marc")
		var e struct{ Error string }
		json.Unmarshal(w.Body.Bytes(), &e)
		return w.Code, e.Error
	}
	for _, name := range []string{"Pare\nfeu", "Pare\rfeu", "Pare\x00feu", "Pare\tfeu", "Pare\u202efeu", "Pare\u200ffeu", "Pare\u2066feu", "Pare\x7ffeu",
		"Pare\u200bfeu", "Pare\u200cfeu", "Pare\u200dfeu", "Pare\u2060feu", "Pare\ufefffeu", "Pare\u2028feu", "Pare\u2029feu", "Pare\u00adfeu"} {
		code, msg := erreur(name)
		if code != http.StatusBadRequest || msg == "" || strings.Contains(msg, "100") {
			t.Errorf("%q: %d %q", name, code, msg)
		}
	}
	if code, msg := erreur(strings.Repeat("n", 101)); code != http.StatusBadRequest || !strings.Contains(msg, "100") {
		t.Errorf("long: %d %q", code, msg)
	}
	// Invalid UTF-8 is said so, neither long nor invisible.
	_, invisible := erreur("Pare\nfeu")
	if code, msg := erreur("Pare\xfffeu"); code != http.StatusBadRequest || msg == "" || msg == invisible || strings.Contains(msg, "100") {
		t.Errorf("invalid UTF-8: %d %q", code, msg)
	}
	if code, _ := erreur("Pare-feu · étage 2 (أ)"); code != http.StatusOK {
		t.Errorf("plain name: %d", code)
	}
}
