package agentproto

import (
	"strconv"
	"strings"
)

// VersionAgentMin is the first agent version that serves the tools, the
// shell and the tcp stream of the SSH jump; an older agent ignores their
// requests without answering.
var VersionAgentMin = [3]int{0, 4, 0}

// VersionAgentScripts is the first agent version that serves scripts,
// trust and update through the hub (milestone 5); an older agent ignores
// scripts, execution.*, cle_publication, maj.agent and lister without
// answering.
var VersionAgentScripts = [3]int{0, 5, 0}

// VersionAgentOperations is the first agent version that serves the
// prepared operations and the structured lines (execution.donnees) of
// milestone 6; an older agent ignores operation without answering, and
// returns the @equipement… lines in the raw output without reporting them.
var VersionAgentOperations = [3]int{0, 6, 0}

// VersionAgentConnexions is the first agent version that reads the host
// name from the prompt of a free console (Port.Hostname) and opens a tcp
// stream to a device's address (CibleAdresse); an older agent sends no
// name and refuses this target ("cible refusée").
var VersionAgentConnexions = [3]int{0, 7, 0}

// VersionAgentPINBoitier is the first agent version that verifies a PIN
// through hashes wrapped by its own key (Techniciens.Enveloppe): 1.0.0,
// the first published after 0.7.0; an older agent, 1.0.0~rc prereleases
// included, receives the shared hash.
var VersionAgentPINBoitier = [3]int{1, 0, 0}

// AgentTropAncien says whether the version announced by the agent
// ("0.3.1", "0.4.0-2-gabc1234") precedes VersionAgentMin. An unreadable
// version ("dev" from an agent built without -ldflags, empty) is
// considered recent.
func AgentTropAncien(version string) bool { return avant(version, VersionAgentMin) }

// AgentSansScripts says whether the version announced by the agent
// precedes VersionAgentScripts, with the same rules as AgentTropAncien.
func AgentSansScripts(version string) bool { return avant(version, VersionAgentScripts) }

// AgentSansOperations says whether the version announced by the agent
// precedes VersionAgentOperations, with the same rules as AgentTropAncien.
func AgentSansOperations(version string) bool { return avant(version, VersionAgentOperations) }

// AgentSansConnexions says whether the version announced by the agent
// precedes VersionAgentConnexions, with the same rules as AgentTropAncien.
func AgentSansConnexions(version string) bool { return avant(version, VersionAgentConnexions) }

// avant says whether version precedes min; an unreadable version is
// considered recent. The first "-" or "+" cuts off a suffix with no
// effect (git describe, metadata); a first "~" marks a prerelease in the
// Debian sense (package "0.6.0~rc.1"), which precedes the version:
// 0.6.0~rc.1 precedes 0.6.0.
func avant(version string, min [3]int) bool {
	v := strings.TrimPrefix(version, "v")
	pre := false
	if i := strings.IndexAny(v, "-+~"); i >= 0 {
		v, pre = v[:i], v[i] == '~'
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	var n [3]int
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 {
			return false
		}
		n[i] = x
	}
	for i := range n {
		if n[i] != min[i] {
			return n[i] < min[i]
		}
	}
	return pre
}

// AgentSansPINBoitier says whether the version announced by the agent
// precedes VersionAgentPINBoitier, with the same rules as AgentTropAncien.
func AgentSansPINBoitier(version string) bool { return avant(version, VersionAgentPINBoitier) }

// VersionAgentWeb is the first agent version that serves the web stream
// (screen of a browser of the box); an older agent refuses it ("type de
// flux non servi").
var VersionAgentWeb = [3]int{1, 1, 0}

// AgentSansWeb says whether the version announced by the agent precedes
// VersionAgentWeb, with the same rules as AgentTropAncien.
func AgentSansWeb(version string) bool { return avant(version, VersionAgentWeb) }
