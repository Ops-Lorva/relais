package statique

import (
	"regexp"
	"strings"
	"testing"
)

// TestSelecteurJSRevue: selecteur.js only inserts as HTML the fragments
// rendered by the server, encodes each address value and only queries
// /sites/search.
func TestSelecteurJSRevue(t *testing.T) {
	b, err := FS.ReadFile("static/js/selecteur.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, m := range regexp.MustCompile(`innerHTML\s*=\s*([^;]+);`).FindAllStringSubmatch(js, -1) {
		if strings.TrimSpace(m[1]) != "html" {
			t.Errorf("innerHTML reçoit %q : seuls les fragments du serveur", m[1])
		}
	}
	if strings.Contains(js, "outerHTML") || strings.Contains(js, "insertAdjacentHTML") || strings.Contains(js, "eval(") {
		t.Error("insertion HTML hors fragment serveur")
	}
	if n := strings.Count(js, "encodeURIComponent("); n < 4 {
		t.Errorf("%d encodeURIComponent", n)
	}
	if !strings.Contains(js, `URL_RECHERCHE = "/sites/search"`) || strings.Contains(js, "http") {
		t.Error("adresse de recherche")
	}
}
