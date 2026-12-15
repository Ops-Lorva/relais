package mcp

import (
	"strings"
	"testing"
)

// TestListWebBookmarks: the site's web bookmarks, read only; another site
// answers as a site that does not exist.
func TestListWebBookmarks(t *testing.T) {
	d, h, _ := banc(t)
	if _, err := d.DB.Exec(`INSERT INTO site_web_bookmarks (id, site_id, name, url, created_at, retired_at) VALUES
		(1, 1, 'Pare-feu', 'https://192.168.1.1/', 1, NULL), (2, 1, 'Ancien', 'http://192.168.1.2/', 1, 2), (3, 2, 'Est', 'http://10.2.0.1/', 1, NULL)`); err != nil {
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
