package agentproto

import "testing"

func TestAgentTropAncien(t *testing.T) {
	for v, ancien := range map[string]bool{
		"0.3.1": true, "0.3.9-2-gabc1234": true, "0.1.0": true, "v0.3.1": true,
		"0.4.0": false, "0.4.0-rc1": false, "0.4.1-dirty": false, "0.10.0": false, "1.0.0": false,
		"dev": false, "test": false, "": false,
	} {
		if got := AgentTropAncien(v); got != ancien {
			t.Errorf("AgentTropAncien(%q) = %v, attendu %v", v, got, ancien)
		}
	}
}
