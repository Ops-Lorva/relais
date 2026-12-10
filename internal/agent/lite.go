package agent

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// virtualPrefixes name the interfaces of containers and virtual machines
// that a shared host may carry (Docker, Podman, CNI, libvirt, LXC): they
// are not the site's network, so a lite agent neither reports nor uses
// them. "br-" with its dash: Docker networks, never a bridge named br0.
var virtualPrefixes = []string{"docker", "br-", "veth", "virbr", "cni", "podman", "lxcbr", "vnet"}

// VirtualInterface says whether nom is a container or virtual machine
// interface of the host.
func VirtualInterface(nom string) bool {
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(nom, p) {
			return true
		}
	}
	return false
}

// DefaultRouteInterface returns the interface of the default IPv4 route
// with the lowest metric, read under racine (proc/net/route); "" without
// one.
func DefaultRouteInterface(racine string) string {
	f, err := os.Open(filepath.Join(racine, "proc/net/route"))
	if err != nil {
		return ""
	}
	defer f.Close()
	const rtfUp = 0x1
	best, metric := "", -1
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		c := strings.Fields(sc.Text())
		if len(c) < 8 || c[1] != "00000000" || c[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(c[3], 16, 32)
		if err != nil || flags&rtfUp == 0 {
			continue
		}
		m, _ := strconv.Atoi(c[6])
		if metric >= 0 && m >= metric {
			continue
		}
		best, metric = c[0], m
	}
	return best
}

// LiteCapabilities returns what a lite agent configured by cfg can serve,
// in a fixed order: the shell and the web screen only with their socket,
// tcp and dns always (Go code), the other tools only when their program
// is installed (look: exec.LookPath). Nothing is ever installed.
func LiteCapabilities(cfg Config, look func(string) (string, error)) []string {
	var caps []string
	if cfg.SocketShell != "" {
		caps = append(caps, agentproto.CapShell)
	}
	caps = append(caps, agentproto.CapTCP)
	if cfg.SocketWeb != "" {
		caps = append(caps, agentproto.CapWeb)
	}
	has := func(name string) bool { _, err := look(name); return err == nil }
	if has("ping") {
		caps = append(caps, agentproto.CapToolPing)
	}
	if has("traceroute") {
		caps = append(caps, agentproto.CapToolTraceroute)
	}
	caps = append(caps, agentproto.CapToolDNS)
	if has("nmap") {
		caps = append(caps, agentproto.CapToolScan)
	}
	if has("dumpcap") {
		caps = append(caps, agentproto.CapToolCapture)
	}
	return caps
}
