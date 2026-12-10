package main

import (
	"regexp"
	"testing"
)

// TestControlConflictsWithLite: the full agent and the lite agent ship the
// same binary path; dpkg must refuse to install both.
func TestControlConflictsWithLite(t *testing.T) {
	if !regexp.MustCompile(`(?m)^Conflicts:.*\brelais-agent-lite\b`).MatchString(lireDeploy(t, "debian/control.in")) {
		t.Error("control.in without Conflicts: relais-agent-lite")
	}
}
