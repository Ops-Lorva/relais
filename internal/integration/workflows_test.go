package integration

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestWorkflowsEpingles : chaque action des workflows GitHub est épinglée
// par le SHA complet d'un commit, son étiquette en commentaire, et chaque
// workflow part sans permission par défaut, chaque job déclarant les
// siennes (F4 de l'audit v1).
func TestWorkflowsEpingles(t *testing.T) {
	fichiers, err := filepath.Glob("../../.github/workflows/*.yml")
	if err != nil || len(fichiers) == 0 {
		t.Fatalf("workflows : %v %v", fichiers, err)
	}
	uses := regexp.MustCompile(`^\s*(?:-\s+)?uses:\s*(\S+)(.*)$`)
	epingle := regexp.MustCompile(`^[\w.-]+/[\w.-]+@[0-9a-f]{40}$`)
	etiquette := regexp.MustCompile(`^\s*#\s*v\d+\.\d+\.\d+\s*$`)
	job := regexp.MustCompile(`^  [\w-]+:\s*$`)
	for _, f := range fichiers {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		lignes := strings.Split(string(b), "\n")
		if !strings.Contains(string(b), "\npermissions: {}\n") && !strings.Contains(string(b), "\npermissions:\n  contents: read\n") {
			t.Errorf("%s : pas de permissions par défaut minimales", filepath.Base(f))
		}
		dansJobs, jobCourant, avecPermissions := false, "", map[string]bool{}
		for i, l := range lignes {
			if m := uses.FindStringSubmatch(l); m != nil {
				if !epingle.MatchString(m[1]) || !etiquette.MatchString(m[2]) {
					t.Errorf("%s:%d : %q non épinglé par SHA avec son étiquette en commentaire", filepath.Base(f), i+1, strings.TrimSpace(l))
				}
			}
			switch {
			case l == "jobs:":
				dansJobs = true
			case dansJobs && job.MatchString(l):
				jobCourant = strings.TrimSpace(strings.TrimSuffix(l, ":"))
				avecPermissions[jobCourant] = false
			case jobCourant != "" && strings.HasPrefix(l, "    permissions:"):
				avecPermissions[jobCourant] = true
			}
		}
		for j, ok := range avecPermissions {
			if !ok && strings.Contains(string(b), "\npermissions: {}\n") {
				t.Errorf("%s : job %s sans permissions déclarées", filepath.Base(f), j)
			}
		}
	}
}
