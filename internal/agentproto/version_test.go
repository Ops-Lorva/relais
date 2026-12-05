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

func TestAgentSansOperations(t *testing.T) {
	for v, ancien := range map[string]bool{
		"0.5.0": true, "0.5.9-2-gabc1234": true, "0.4.0": true, "v0.5.3": true,
		"0.6.0": false, "0.6.0-rc1": false, "0.6.1-dirty": false, "0.10.0": false, "1.0.0": false,
		"dev": false, "": false,
	} {
		if got := AgentSansOperations(v); got != ancien {
			t.Errorf("AgentSansOperations(%q) = %v, attendu %v", v, got, ancien)
		}
	}
}

// TestAgentSansConnexions : la porte de la 0.7.0 (nom lu par la sonde,
// flux tcp vers une adresse d'équipement) suit les règles de avant.
func TestAgentSansConnexions(t *testing.T) {
	if VersionAgentConnexions != [3]int{0, 7, 0} {
		t.Fatalf("VersionAgentConnexions = %v", VersionAgentConnexions)
	}
	for v, ancien := range map[string]bool{
		"0.6.1": true, "0.6.0": true, "0.5.0": true, "v0.6.1": true, "0.6.9-2-gabc1234": true,
		"0.7.0~rc.1": true, "0.7.0~": true,
		"0.7.0": false, "v0.7.0": false, "0.7.0-rc1": false, "0.7.1": false, "0.8.0~rc.1": false, "1.0.0": false,
		"dev": false, "": false, "0.7": false,
	} {
		if got := AgentSansConnexions(v); got != ancien {
			t.Errorf("AgentSansConnexions(%q) = %v, attendu %v", v, got, ancien)
		}
	}
}

// TestAgentSansPINBoitier : la porte du PIN propre au boîtier est la
// 1.0.0, première version publiée qui le vérifie ; une préversion
// 1.0.0~rc la précède, une version illisible (dev) est récente.
func TestAgentSansPINBoitier(t *testing.T) {
	if VersionAgentPINBoitier != [3]int{1, 0, 0} {
		t.Fatalf("VersionAgentPINBoitier = %v", VersionAgentPINBoitier)
	}
	for v, ancien := range map[string]bool{
		"0.7.0": true, "v0.7.0": true, "0.7.9-2-gabc1234": true, "0.6.0": true, "0.9.9": true,
		"1.0.0~rc.1": true, "1.0.0~": true,
		"1.0.0": false, "v1.0.0": false, "1.0.0-3-gabc1234": false, "1.0.1": false, "1.1.0~rc.1": false, "2.0.0": false,
		"dev": false, "": false, "1.0": false,
	} {
		if got := AgentSansPINBoitier(v); got != ancien {
			t.Errorf("AgentSansPINBoitier(%q) = %v, attendu %v", v, got, ancien)
		}
	}
}

// TestAvant : « - » et « + » coupent un suffixe sans effet sur la
// comparaison (git describe, métadonnées) ; « ~ » marque une préversion
// au sens Debian, qui précède la version (0.6.0~rc.1 < 0.6.0) ; une
// version vide ou illisible est tenue pour récente.
func TestAvant(t *testing.T) {
	min := [3]int{0, 6, 0}
	for _, c := range []struct {
		v     string
		avant bool
	}{
		// Versions nues, égales comprises.
		{"0.6.0", false}, {"v0.6.0", false}, {"0.5.9", true}, {"0.6.1", false}, {"1.0.0", false}, {"0.10.0", false},
		// « - » : suffixe coupé, sans effet.
		{"0.6.0-rc1", false}, {"0.6.0-2-gabc1234", false}, {"0.5.9-2-gabc1234", true}, {"0.6.1-dirty", false},
		// « + » : suffixe coupé, sans effet.
		{"0.6.0+build.1", false}, {"0.5.9+build.1", true}, {"0.6.0+git~1", false},
		// « ~ » : préversion Debian, avant la version.
		{"0.6.0~rc.1", true}, {"v0.6.0~rc.1", true}, {"0.6.0~", true}, {"0.6.0~rc.1-1", true}, {"0.5.1~rc.1", true},
		{"0.6.1~rc.1", false}, {"0.7.0~rc.1", false}, {"1.0.0~beta", false},
		// Vide ou illisible : récente.
		{"", false}, {"dev", false}, {"test", false}, {"0.6", false}, {"a.b.c", false}, {"0.5.x~rc.1", false},
		{"~rc.1", false}, {"0.5.-1", false}, {"0.5.1.2", false},
	} {
		if got := avant(c.v, min); got != c.avant {
			t.Errorf("avant(%q, 0.6.0) = %v, attendu %v", c.v, got, c.avant)
		}
	}
}
