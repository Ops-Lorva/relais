package mcp

import (
	"strings"
	"testing"
)

// TestListWebBookmarks: the site's web bookmarks, read only, for an
// account with the Web tab's right only; another site answers as a site
// that does not exist.
func TestListWebBookmarks(t *testing.T) {
	d, h, _ := banc(t)
	if _, err := d.DB.Exec(`INSERT INTO site_web_bookmarks (id, site_id, name, url, created_at, retired_at) VALUES
		(1, 1, 'Pare-feu', 'https://192.168.1.1/', 1, NULL), (2, 1, 'Ancien', 'http://192.168.1.2/', 1, 2), (3, 2, 'Est', 'http://10.2.0.1/', 1, NULL)`); err != nil {
		t.Fatal(err)
	}
	// Without web.ouvrir, the Web tab's right: neither listed nor served.
	if x := moderne(t, h, cleLea, "tools/call", map[string]any{"name": "list_web_bookmarks", "arguments": map[string]any{"site_id": 1}}); x.Error == nil ||
		!strings.Contains(x.Brut, "unknown tool") || strings.Contains(x.Brut, "Pare-feu") {
		t.Fatalf("without web.ouvrir: %s", x.Brut)
	}
	if w := poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil); strings.Contains(w.Body.String(), "list_web_bookmarks") {
		t.Error("listed without web.ouvrir")
	}
	if w := poster(h, cleAda, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil); !strings.Contains(w.Body.String(), "list_web_bookmarks") {
		t.Error("not listed for an admin")
	}
	if _, err := d.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (50, 'web.ouvrir', 1)`); err != nil {
		t.Fatal(err)
	}
	text, isError := appeler(t, h, cleLea, "list_web_bookmarks", map[string]any{"site_id": 1})
	if isError || !strings.Contains(text, `{"id":1,"name":"Pare-feu","url":"https://192.168.1.1/"}`) || strings.Contains(text, "Ancien") || strings.Contains(text, "10.2.0.1") {
		t.Fatalf("%v %s", isError, text)
	}
	if text, isError = appeler(t, h, cleLea, "list_web_bookmarks", map[string]any{"site_id": 2}); !isError || !strings.Contains(text, "site not found") {
		t.Errorf("invisible site: %v %s", isError, text)
	}
	if o := outilsParNom["list_web_bookmarks"]; o == nil || o.writes {
		t.Error("list_web_bookmarks writes")
	}
}
