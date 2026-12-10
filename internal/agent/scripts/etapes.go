package scripts

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// motifEtape: "@etape N [ok|ko|encours [message]]" on standard output;
// without a status, the step is announced (in progress).
var motifEtape = regexp.MustCompile(`^@etape ([0-9]{1,4})(?: +(ok|ko|encours)(?: +(.*))?)? *$`)

// lireEtape reads a step line; n is the number of steps of the manifest.
// False: ordinary line.
func lireEtape(ligne string, n int) (agentproto.ExecutionEtat, bool) {
	m := motifEtape.FindStringSubmatch(ligne)
	if m == nil {
		return agentproto.ExecutionEtat{}, false
	}
	rang, err := strconv.Atoi(m[1])
	if err != nil || rang < 1 || rang > n {
		return agentproto.ExecutionEtat{}, false
	}
	statut := m[2]
	if statut == "" {
		statut = agentproto.StatutEnCours
	}
	return agentproto.ExecutionEtat{Etape: rang, Statut: statut, Message: strings.TrimSpace(m[3])}, true
}

// dernieresEtapes returns the last state of each step, in order.
func dernieresEtapes(l []agentproto.ExecutionEtat) []agentproto.ExecutionEtat {
	par := map[int]agentproto.ExecutionEtat{}
	for _, e := range l {
		par[e.Etape] = e
	}
	r := make([]agentproto.ExecutionEtat, 0, len(par))
	for _, e := range par {
		r = append(r, e)
	}
	sort.Slice(r, func(i, j int) bool { return r[i].Etape < r[j].Etape })
	return r
}
