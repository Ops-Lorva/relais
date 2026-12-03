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

// InterfaceVoisins est l'interface où sont écoutés CDP et LLDP.
const InterfaceVoisins = "eth0"

// voisins rend les voisins CDP et LLDP vus sur eth0 ; remplacé en test.
var voisins = voisinsEth0

var (
	ecouteEth0     = lldp.NouvelleEcoute()
	demarrerEcoute sync.Once
)

// voisinsEth0 démarre l'écoute d'eth0 au premier appel (le service lit
// l'état dès son lancement) et rend les voisins en cours.
func voisinsEth0() []agentproto.Voisin {
	demarrerEcoute.Do(func() { go ecouterEth0() })
	return ecouteEth0.Voisins()
}

// ecouterEth0 écoute tant que l'agent tourne ; eth0 absente ou socket
// refusée (pas de CAP_NET_RAW) : nouvel essai toutes les 30 s, une seule
// ligne au journal.
func ecouterEth0() {
	var signale string
	for {
		err := ecouteEth0.Ecouter(context.Background(), InterfaceVoisins)
		if err != nil && err.Error() != signale {
			signale = err.Error()
			log.Printf("voisins CDP/LLDP : %v", err)
		}
		time.Sleep(30 * time.Second)
	}
}

// InterfaceTunnel dit si nom est un tunnel : relais0 vers le hub, wg*
// d'administration, tun*, tap*. Ses adresses ne sont jamais celles du
// réseau client.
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

// InterfaceGestion dit si nom porte le Wi‑Fi de gestion (point d'accès
// partagé, 10.42.0.1) : ses adresses ne sont pas celles du réseau client.
func InterfaceGestion(nom string) bool { return nom == nm.InterfaceWifi }

// Interface est une interface réseau et ses adresses.
type Interface struct {
	Nom      string
	Flags    net.Flags
	Adresses []net.Addr
}

// InterfacesSysteme lit les interfaces du système.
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

// ProfilNmcli rend la sortie de nmcli (connexions actives) ; erreur si
// nmcli n'est pas installé.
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

// LireReseau décrit le réseau du boîtier : adresses IPv4 des interfaces
// actives hors boucle locale, tunnels et Wi‑Fi de gestion, interfaces (type lu sous sys/class/net),
// passerelle par défaut lue dans proc/net/route, profil NetworkManager
// actif hors relais-wifi, voisins CDP et LLDP.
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

// interfaceReseau décrit i : type d'après sys/class/net/<nom> (DEVTYPE de
// uevent, sinon type ARP 1 : ethernet), « up » si active avec un lien.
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

// passerelle rend la passerelle de la route par défaut de plus petite métrique.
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
	sc.Scan() // en-tête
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
