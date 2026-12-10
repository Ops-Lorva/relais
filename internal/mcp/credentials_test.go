package mcp

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

// TestListCredentials: the site's credentials by id and name, with the
// fields that are set and never a value, the user name included; a site
// the account does not see answers as a site that does not exist.
func TestListCredentials(t *testing.T) {
	_, h, sealed := banc(t)
	text, isError := appeler(t, h, cleLea, "list_credentials", map[string]any{"site_id": 1})
	if isError {
		t.Fatalf("refused: %s", text)
	}
	for _, want := range []string{`"id":7`, `"name":"Admin switchs"`, `"scope":"site"`,
		`"has_username":true`, `"has_password":true`, `"has_enable":false`, `"has_ssh_key":false`, `"has_snmp":false`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s: %s", want, text)
		}
	}
	forbidden := []string{secretUtilisateur, secretMdp}
	for _, s := range sealed {
		forbidden = append(forbidden, base64.StdEncoding.EncodeToString(s), hex.EncodeToString(s))
	}
	for _, x := range forbidden {
		if strings.Contains(text, x) {
			t.Errorf("answer holds %q: %s", x, text)
		}
	}
	if text, isError = appeler(t, h, cleLea, "list_credentials", map[string]any{"site_id": 2}); !isError || !strings.Contains(text, "site not found") {
		t.Errorf("invisible site: %v %s", isError, text)
	}
}
