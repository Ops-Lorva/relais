package scripts

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Network confinement of the scripts: relais-script@.service closes the
// tunnel (RestrictNetworkInterfaces=~relais0), which systemd silently
// ignores if the kernel lacks the cgroup BPF it requires (cgroup v2,
// kernel 5.7 at least). The agent checks it at startup: it logs it and
// reports it to the hub, without blocking anything (red team J5,
// docs/en/scripts.md).
var (
	cheminControleurs  = "/sys/fs/cgroup/cgroup.controllers"
	cheminVersionNoyau = "/proc/sys/kernel/osrelease"
)

// RefErreurReseau: reference of the erreur message that reports to the
// hub a network confinement not enforced.
const RefErreurReseau = agentproto.RefScriptsReseau

// ConfinementReseau returns why the tunnel is not closed to the scripts
// on this kernel, "" if it is.
func ConfinementReseau() string {
	v, err := os.ReadFile(cheminVersionNoyau)
	if err != nil {
		return fmt.Sprintf("version du noyau illisible (%v) : RestrictNetworkInterfaces peut être ignoré, le tunnel reste ouvert aux scripts", err)
	}
	return confinementReseau(cheminControleurs, strings.TrimSpace(string(v)))
}

// confinementReseau: controleurs is the cgroup.controllers of the cgroup
// v2 root, version the kernel version (osrelease).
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

// versionNoyau reads "6.12.63+deb13-amd64" as 6 and 12.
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
