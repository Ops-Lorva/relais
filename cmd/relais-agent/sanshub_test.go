package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestAgentSansHub: the agent ships nothing from the hub — neither SQLite
// (ncruces), nor internal/app, nor the database.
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
