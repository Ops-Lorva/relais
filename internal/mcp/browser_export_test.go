package mcp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/identifiants"
)

// TestNoBrowserExport: the credentials' browser export is never reachable
// through the MCP, an AI never reads a password value: no tool is named
// or described after it, no tool's answer carries a credential value or
// an export header (even for an account that may reveal values), the
// package never calls the export, and an API key does not open the
// export's address.
func TestNoBrowserExport(t *testing.T) {
	d, h, _ := banc(t)
	headers := []string{"name,url,username,password", "url,username,password,httpRealm", "Title,URL,Username,Password"}
	for _, nom := range nomsOutils {
		o := outilsParNom[nom]
		texte := strings.ToLower(o.Name + " " + o.Title + " " + o.Description)
		if strings.Contains(texte, "export") || strings.Contains(texte, "csv") {
			t.Errorf("%s: named or described as an export", nom)
		}
		if slices.Contains(commandTools, nom) {
			// Run on a box, never on the vault: TestRunCommandsRefusals.
			continue
		}
		args := map[string]any{"site_id": 1}
		switch nom {
		case "list_sites":
			args = nil
		case "get_network":
			args["network_id"] = 10
		case "get_equipment":
			args["equipment_id"] = 21
		}
		for k, v := range writeArgs(nom) {
			args[k] = v
		}
		for _, cle := range []string{cleAda, cleLea} {
			if cle == cleLea && outilsParNom[nom].droit != "" {
				// A function right Léa does not have: TestListWebBookmarks.
				continue
			}
			texte, _ := appeler(t, h, cle, nom, args)
			for _, x := range append([]string{secretUtilisateur, secretMdp}, headers...) {
				if strings.Contains(texte, x) {
					t.Errorf("%s: answer with %q", nom, x)
				}
			}
		}
	}

	// No source of the package reaches the export, its address or its devices.
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range sources {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range []string{"credentials/export", "WebTargets", "BrowserFormats"} {
			if strings.Contains(string(b), x) {
				t.Errorf("%s refers to %s", f, x)
			}
		}
	}

	// An API key does not open the export's address.
	mux := http.NewServeMux()
	identifiants.Register(mux, d)
	r := httptest.NewRequest("POST", "/sites/1/credentials/export", strings.NewReader(url.Values{"format": {"chrome"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Authorization", "Bearer "+cleAda)
	w := httptest.NewRecorder()
	auth.Middleware(d, mux).ServeHTTP(w, r)
	if w.Code == http.StatusOK || strings.Contains(w.Body.String(), secretMdp) {
		t.Errorf("export with an API key: %d", w.Code)
	}
}
