package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestComposeHubHardened: the hub runs without any capability nor
// privilege gain, on a read-only root with a /tmp in memory and a bound
// number of tasks; no memory limit by default (large uploads).
func TestComposeHubHardened(t *testing.T) {
	b, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Services map[string]struct {
			ReadOnly    bool     `yaml:"read_only"`
			Privileged  bool     `yaml:"privileged"`
			Tmpfs       []string `yaml:"tmpfs"`
			CapDrop     []string `yaml:"cap_drop"`
			CapAdd      []string `yaml:"cap_add"`
			SecurityOpt []string `yaml:"security_opt"`
			PidsLimit   int      `yaml:"pids_limit"`
			MemLimit    string   `yaml:"mem_limit"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	s, ok := c.Services["relais-hub"]
	if !ok {
		t.Fatal("no relais-hub service")
	}
	if !slices.Equal(s.CapDrop, []string{"ALL"}) || len(s.CapAdd) != 0 || s.Privileged {
		t.Errorf("cap_drop %v, cap_add %v, privileged %v", s.CapDrop, s.CapAdd, s.Privileged)
	}
	if !slices.Contains(s.SecurityOpt, "no-new-privileges:true") {
		t.Errorf("security_opt %v", s.SecurityOpt)
	}
	if !s.ReadOnly || !slices.ContainsFunc(s.Tmpfs, func(m string) bool { return strings.HasPrefix(m, "/tmp:") }) {
		t.Errorf("read_only %v, tmpfs %v", s.ReadOnly, s.Tmpfs)
	}
	if s.PidsLimit <= 0 || s.MemLimit != "" {
		t.Errorf("pids_limit %d, mem_limit %q", s.PidsLimit, s.MemLimit)
	}
}
