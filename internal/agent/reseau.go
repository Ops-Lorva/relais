package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/lldp"
	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// InterfaceVoisins is the interface where CDP and LLDP are listened to.
const InterfaceVoisins = "eth0"

// voisins returns the CDP and LLDP neighbours seen on eth0; replaced in
// tests.
var voisins = voisinsEth0

var (
	ecouteEth0     = lldp.NouvelleEcoute()
	demarrerEcoute sync.Once
)

// voisinsEth0 starts listening on eth0 on the first call (the service
// reads the state as soon as it starts) and returns the current
// neighbours.
func voisinsEth0() []agentproto.Voisin {
	demarrerEcoute.Do(func() { go ecouterEth0() })
	return ecouteEth0.Voisins()
}

// neighboursInterface returns the interface to listen to, read before
// each attempt: InterfaceVoisins, or in lite the default route's
// (NeighboursOnDefaultRoute).
var neighboursInterface = func() string { return InterfaceVoisins }

// NeighboursOnDefaultRoute makes CDP and LLDP be listened to on the
// interface of the default route read under racine (proc/net/route),
// InterfaceVoisins without one: a shared host has no eth0 of ours. Called
// by the lite service before the first state is read.
func NeighboursOnDefaultRoute(racine string) {
	neighboursInterface = func() string {
		if nom := DefaultRouteInterface(racine); nom != "" {
			return nom
		}
		return InterfaceVoisins
	}
}

// ecouterEth0 listens as long as the agent runs; eth0 absent or socket
// refused (no CAP_NET_RAW): new attempt every 30 s, a single journal line.
func ecouterEth0() {
	var signale string
	for {
		err := ecouteEth0.Ecouter(context.Background(), neighboursInterface())
		if err != nil && err.Error() != signale {
			signale = err.Error()
			log.Printf("voisins CDP/LLDP : %v", err)
		}
		time.Sleep(30 * time.Second)
	}
}

// InterfaceTunnel says whether nom is a tunnel: relais0 to the hub,
// administration wg*, tun*, tap*. Its addresses are never those of the
// client network.
func InterfaceTunnel(nom string) bool {
	if nom == NomInterface {
		return true
	}
	for _, p := range []string{"wg", "tun", "tap"} {
		if strings.HasPrefix(nom, p) {
			return true
		}
	}
	return false
}

// InterfaceGestion says whether nom carries the management Wi‑Fi (shared
// access point, 10.42.0.1): its addresses are not those of the client
// network.
func InterfaceGestion(nom string) bool { return nom == nm.InterfaceWifi }

// Interface is a network interface and its addresses.
type Interface struct {
	Nom      string
	Flags    net.Flags
	Adresses []net.Addr
}

// InterfacesSysteme reads the system's interfaces.
func InterfacesSysteme() ([]Interface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]Interface, 0, len(ifs))
	for _, i := range ifs {
		a, err := i.Addrs()
		if err != nil {
			continue
		}
		out = append(out, Interface{Nom: i.Name, Flags: i.Flags, Adresses: a})
	}
	return out, nil
}

// ProfilNmcli returns nmcli's output (active connections); error if nmcli
// is not installed.
func ProfilNmcli() (string, error) {
	chemin, err := exec.LookPath("nmcli")
	if err != nil {
		return "", err
	}
	ctx, fin := context.WithTimeout(context.Background(), 3*time.Second)
	defer fin()
	out, err := exec.CommandContext(ctx, chemin, "-t", "-f", "NAME", "connection", "show", "--active").Output()
	return string(out), err
}

// LireReseau describes the box's network: IPv4 addresses of the active
// interfaces except loopback, tunnels and management Wi‑Fi, interfaces
// (type read under sys/class/net), default gateway read from
// proc/net/route, active NetworkManager profile other than relais-wifi,
// CDP and LLDP neighbours.
func LireReseau(racine string, ifaces func() ([]Interface, error), nmcli func() (string, error)) agentproto.Reseau {
	r := agentproto.Reseau{Adresses: []string{}}
	if lst, err := ifaces(); err == nil {
		for _, i := range lst {
			if i.Flags&net.FlagLoopback != 0 {
				continue
			}
			r.Interfaces = append(r.Interfaces, interfaceReseau(racine, i))
			if i.Flags&net.FlagUp == 0 || InterfaceTunnel(i.Nom) || InterfaceGestion(i.Nom) {
				continue
			}
			for _, a := range i.Adresses {
				ipn, ok := a.(*net.IPNet)
				if !ok || ipn.IP.To4() == nil {
					continue
				}
				taille, _ := ipn.Mask.Size()
				r.Adresses = append(r.Adresses, ipn.IP.To4().String()+"/"+strconv.Itoa(taille))
			}
		}
	}
	r.Passerelle = passerelle(filepath.Join(racine, "proc/net/route"))
	if out, err := nmcli(); err == nil {
		for _, l := range strings.Split(out, "\n") {
			if l = strings.TrimSpace(l); l != "" && l != nm.NomWifi {
				r.Profil = l
				break
			}
		}
	}
	if v := voisins(); len(v) > 0 {
		r.Voisins = v
		r.Voisin = &v[0]
	}
	return r
}

// interfaceReseau describes i: type according to sys/class/net/<nom>
// (DEVTYPE of uevent, otherwise ARP type 1: ethernet), "up" if active
// with a link.
func interfaceReseau(racine string, i Interface) agentproto.InterfaceReseau {
	ir := agentproto.InterfaceReseau{Nom: i.Nom, Type: "autre", Etat: "down"}
	if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagRunning != 0 {
		ir.Etat = "up"
	}
	dossier := filepath.Join(racine, "sys/class/net", i.Nom)
	devtype := ""
	if b, err := os.ReadFile(filepath.Join(dossier, "uevent")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "DEVTYPE="); ok {
				devtype = strings.TrimSpace(v)
			}
		}
	}
	switch devtype {
	case "wlan":
		ir.Type = "wifi"
	case "vlan", "wireguard", "bridge":
		ir.Type = devtype
	case "":
		if b, err := os.ReadFile(filepath.Join(dossier, "type")); err == nil && strings.TrimSpace(string(b)) == "1" {
			ir.Type = "ethernet"
		}
	}
	for _, a := range i.Adresses {
		if ipn, ok := a.(*net.IPNet); ok {
			taille, _ := ipn.Mask.Size()
			ip := ipn.IP.String()
			if v4 := ipn.IP.To4(); v4 != nil {
				ip = v4.String()
			}
			ir.Adresses = append(ir.Adresses, ip+"/"+strconv.Itoa(taille))
		}
	}
	return ir
}

// passerelle returns the gateway of the default route with the lowest metric.
func passerelle(chemin string) string {
	f, err := os.Open(chemin)
	if err != nil {
		return ""
	}
	defer f.Close()
	const (
		rtfUp      = 0x1
		rtfGateway = 0x2
	)
	meilleure, metrique := "", -1
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		c := strings.Fields(sc.Text())
		if len(c) < 7 || c[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(c[3], 16, 32)
		if err != nil || flags&(rtfUp|rtfGateway) != rtfUp|rtfGateway {
			continue
		}
		b, err := hex.DecodeString(c[2])
		if err != nil || len(b) != 4 {
			continue
		}
		m, _ := strconv.Atoi(c[6])
		if metrique >= 0 && m >= metrique {
			continue
		}
		ip := make(net.IP, 4)
		binary.LittleEndian.PutUint32(ip, binary.BigEndian.Uint32(b))
		meilleure, metrique = ip.String(), m
	}
	return meilleure
}
