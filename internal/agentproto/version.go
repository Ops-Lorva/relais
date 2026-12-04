package agentproto

import (
	"strconv"
	"strings"
)

// VersionAgentMin est la première version d'agent qui sert les outils,
// le shell et le flux tcp du rebond SSH ; un agent plus ancien ignore
// leurs demandes sans répondre.
var VersionAgentMin = [3]int{0, 4, 0}

// AgentTropAncien dit si la version annoncée par l'agent (« 0.3.1 »,
// « 0.4.0-2-gabc1234 ») précède VersionAgentMin. Une version illisible
// (« dev » d'un agent compilé sans -ldflags, vide) est tenue pour récente.
func AgentTropAncien(version string) bool {
	v := strings.TrimPrefix(version, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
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
		if n[i] != VersionAgentMin[i] {
			return n[i] < VersionAgentMin[i]
		}
	}
	return false
}
