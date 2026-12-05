package scripts

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Confinement réseau des scripts : relais-script@.service ferme le tunnel
// (RestrictNetworkInterfaces=~relais0), que systemd ignore sans rien dire
// si le noyau n'a pas le BPF de cgroup qu'il demande (cgroup v2, noyau 5.7
// au moins). L'agent le vérifie au démarrage : il le journalise et le
// signale au hub, sans rien bloquer (red team J5, docs/en/scripts.md).
var (
	cheminControleurs  = "/sys/fs/cgroup/cgroup.controllers"
	cheminVersionNoyau = "/proc/sys/kernel/osrelease"
)

// RefErreurReseau : référence du message erreur qui signale au hub un
// confinement réseau non tenu.
const RefErreurReseau = agentproto.RefScriptsReseau

// ConfinementReseau rend pourquoi le tunnel n'est pas fermé aux scripts
// sur ce noyau, "" s'il l'est.
func ConfinementReseau() string {
	v, err := os.ReadFile(cheminVersionNoyau)
	if err != nil {
		return fmt.Sprintf("version du noyau illisible (%v) : RestrictNetworkInterfaces peut être ignoré, le tunnel reste ouvert aux scripts", err)
	}
	return confinementReseau(cheminControleurs, strings.TrimSpace(string(v)))
}

// confinementReseau : controleurs est le cgroup.controllers de la racine
// cgroup v2, version la version du noyau (osrelease).
func confinementReseau(controleurs, version string) string {
	if _, err := os.Stat(controleurs); err != nil {
		return "cgroup v2 absent : RestrictNetworkInterfaces est ignoré, le tunnel reste ouvert aux scripts"
	}
	majeure, mineure, ok := versionNoyau(version)
	if !ok || majeure < 5 || majeure == 5 && mineure < 7 {
		return fmt.Sprintf("noyau %s antérieur à 5.7 : RestrictNetworkInterfaces est ignoré, le tunnel reste ouvert aux scripts", version)
	}
	return ""
}

// versionNoyau lit « 6.12.63+deb13-amd64 » en 6 et 12.
func versionNoyau(v string) (int, int, bool) {
	p := strings.SplitN(v, ".", 3)
	if len(p) < 2 {
		return 0, 0, false
	}
	majeure, err := strconv.Atoi(p[0])
	if err != nil {
		return 0, 0, false
	}
	n := 0
	for n < len(p[1]) && p[1][n] >= '0' && p[1][n] <= '9' {
		n++
	}
	mineure, err := strconv.Atoi(p[1][:n])
	if err != nil {
		return 0, 0, false
	}
	return majeure, mineure, true
}
