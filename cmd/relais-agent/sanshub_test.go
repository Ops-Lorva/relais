package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestAgentSansHub : l'agent n'embarque rien du hub — ni SQLite (ncruces),
// ni internal/app, ni la base.
func TestAgentSansHub(t *testing.T) {
	sortie, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list : %v", err)
	}
	for _, dep := range strings.Fields(string(sortie)) {
		if strings.Contains(dep, "ncruces") || strings.HasSuffix(dep, "/internal/app") || strings.Contains(dep, "/internal/app/") ||
			strings.HasSuffix(dep, "/internal/store") {
			t.Errorf("dépendance du hub dans l'agent : %s", dep)
		}
	}
	if !strings.Contains(string(sortie), "/internal/agent/web") || !strings.Contains(string(sortie), "/internal/statique") {
		t.Errorf("page web locale absente de l'agent :\n%s", sortie)
	}
}
