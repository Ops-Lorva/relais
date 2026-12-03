package nm

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ErrProfilInvalide : le profil est refusé avant d'écrire quoi que ce soit.
var ErrProfilInvalide = errors.New("profil invalide")

// Wi‑Fi de gestion : point d'accès WPA2 sur wlan0, 10.42.0.1/24, DHCP et
// DNS fournis aux clients par NetworkManager (mode shared).
const (
	NomWifi       = Prefixe + "wifi"
	InterfaceWifi = "wlan0"
	AdresseWifi   = "10.42.0.1/24"
)

// Limites d'un profil.
const (
	longueurNomMax = 48
	mtuMin, mtuMax = 576, 9000
	vlanMin        = 1
	vlanMax        = 4094
)

// nomInterface : nom d'interface Linux (15 caractères au plus), sans rien
// qu'un outil puisse lire comme une option.
var nomInterface = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,14}$`)

var vitesses = []int{10, 100, 1000, 2500, 5000, 10000}

func invalide(format string, args ...any) error {
	return fmt.Errorf("%w : %s", ErrProfilInvalide, fmt.Sprintf(format, args...))
}

// Traduire rend les connexions d'un profil : une par interface
// (relais-<profil>-<iface>) puis une par VLAN (relais-<profil>-vlan<id>,
// relais-<profil>-<parent>-vlan<id> si l'ID sert sur plusieurs parents).
// La passerelle, les DNS du profil puis dnsSecours (réglage du hub, les
// invalides écartés) vont à la connexion de la passerelle, à défaut à la
// première qui a une adresse. Tout est vérifié avant : un profil invalide
// rend ErrProfilInvalide et aucune connexion.
func Traduire(p agentproto.Profil, dnsSecours []string) ([]Spec, error) {
	if err := validerNom(p.Nom); err != nil {
		return nil, err
	}
	if len(p.Interfaces) == 0 {
		return nil, invalide("aucune interface")
	}
	var specs []Spec
	for _, i := range p.Interfaces {
		if !nomInterface.MatchString(i.Nom) || strings.Contains(i.Nom, ".") {
			return nil, invalide("interface %q", i.Nom)
		}
		if slices.ContainsFunc(specs, func(s Spec) bool { return s.Interface == i.Nom }) {
			return nil, invalide("interface %s en double", i.Nom)
		}
		if err := validerVitesse(i.Vitesse, i.Duplex); err != nil {
			return nil, err
		}
		s := Spec{Nom: Prefixe + p.Nom + "-" + i.Nom, Type: "ethernet", Interface: i.Nom,
			Mode: i.Mode, Adresses: i.Adresses, MTU: i.MTU, Vitesse: i.Vitesse, Duplex: i.Duplex}
		if err := validerAdressage(i.Nom, s.Mode, s.Adresses, s.MTU); err != nil {
			return nil, err
		}
		specs = append(specs, s)
	}
	parents := map[int]int{} // ID → nombre de parents
	for _, v := range p.VLANs {
		parents[v.ID]++
	}
	for _, v := range p.VLANs {
		if v.ID < vlanMin || v.ID > vlanMax {
			return nil, invalide("VLAN %d hors de %d–%d", v.ID, vlanMin, vlanMax)
		}
		if !slices.ContainsFunc(p.Interfaces, func(i agentproto.InterfaceProfil) bool { return i.Nom == v.Parent }) {
			return nil, invalide("VLAN %d : parent %q absent du profil", v.ID, v.Parent)
		}
		iface := v.Parent + "." + strconv.Itoa(v.ID)
		if slices.ContainsFunc(specs, func(s Spec) bool { return s.Interface == iface }) {
			return nil, invalide("VLAN %d en double sur %s", v.ID, v.Parent)
		}
		if len(iface) > 15 {
			return nil, invalide("interface %s trop longue", iface)
		}
		nom := Prefixe + p.Nom + "-vlan" + strconv.Itoa(v.ID)
		if parents[v.ID] > 1 {
			nom = Prefixe + p.Nom + "-" + v.Parent + "-vlan" + strconv.Itoa(v.ID)
		}
		s := Spec{Nom: nom, Type: "vlan", Interface: iface, Parent: v.Parent, VLAN: v.ID,
			Mode: v.Mode, Adresses: v.Adresses, MTU: v.MTU}
		if err := validerAdressage(iface, s.Mode, s.Adresses, s.MTU); err != nil {
			return nil, err
		}
		specs = append(specs, s)
	}
	trouver := func(iface string) int {
		return slices.IndexFunc(specs, func(s Spec) bool { return s.Interface == iface })
	}

	// Passerelle : une seule, sur une interface du profil qui a une
	// adresse, dans un de ses réseaux si l'adresse est fixe.
	porteuse := -1
	if g := p.Passerelle; g != nil {
		a, err := netip.ParseAddr(g.Adresse)
		if err != nil || !a.Is4() {
			return nil, invalide("passerelle %q", g.Adresse)
		}
		porteuse = trouver(g.Interface)
		if porteuse < 0 {
			return nil, invalide("passerelle sur %q, absente du profil", g.Interface)
		}
		s := &specs[porteuse]
		switch {
		case s.Mode == "aucun":
			return nil, invalide("passerelle sur %s, sans adresse", s.Interface)
		case s.Mode == "fixe" && !dansUnReseau(a, s.Adresses):
			return nil, invalide("passerelle %s hors des réseaux de %s", a, s.Interface)
		}
		s.Passerelle = a.String()
		for i := range specs {
			specs[i].SansDefaut = i != porteuse
		}
	}

	for _, r := range p.Routes {
		reseau, err := netip.ParsePrefix(r.Reseau)
		if err != nil || !reseau.Addr().Is4() {
			return nil, invalide("route %q", r.Reseau)
		}
		via, err := netip.ParseAddr(r.Via)
		if err != nil || !via.Is4() {
			return nil, invalide("route %s : via %q", r.Reseau, r.Via)
		}
		i := -1
		if r.Interface != "" {
			i = trouver(r.Interface)
		} else {
			i = slices.IndexFunc(specs, func(s Spec) bool { return dansUnReseau(via, s.Adresses) })
		}
		if i < 0 {
			return nil, invalide("route %s : interface introuvable", r.Reseau)
		}
		specs[i].Routes = append(specs[i].Routes, agentproto.Route{Reseau: reseau.Masked().String(), Via: via.String(), Interface: specs[i].Interface})
	}

	var dns []string
	for _, d := range p.DNS {
		a, err := netip.ParseAddr(d)
		if err != nil || !a.Is4() {
			return nil, invalide("DNS %q", d)
		}
		if !slices.Contains(dns, a.String()) {
			dns = append(dns, a.String())
		}
	}
	for _, d := range dnsSecours {
		if a, err := netip.ParseAddr(d); err == nil && a.Is4() && !slices.Contains(dns, a.String()) {
			dns = append(dns, a.String())
		}
	}
	if len(dns) > 0 {
		i := porteuse
		if i < 0 {
			i = slices.IndexFunc(specs, func(s Spec) bool { return s.Mode != "aucun" })
		}
		if i >= 0 {
			specs[i].DNS = dns
		}
	}
	return specs, nil
}

// PointDAcces rend la connexion du Wi‑Fi de gestion.
func PointDAcces(ssid, mdp string) Spec {
	return Spec{Nom: NomWifi, Type: "wifi-ap", Interface: InterfaceWifi, Mode: "partage",
		Adresses: []string{AdresseWifi}, SSID: ssid, MotDePasse: mdp, Auto: true, SansDefaut: true}
}

// DHCP rend la connexion de repli relais-dhcp-<iface>.
func DHCP(iface string) Spec {
	return Spec{Nom: Prefixe + "dhcp-" + iface, Type: "ethernet", Interface: iface, Mode: "dhcp"}
}

func validerNom(nom string) error {
	if nom == "" || strings.TrimSpace(nom) != nom || utf8.RuneCountInString(nom) > longueurNomMax || !utf8.ValidString(nom) {
		return invalide("nom %q", nom)
	}
	for _, r := range nom {
		if !unicode.IsPrint(r) {
			return invalide("nom %q", nom)
		}
	}
	return nil
}

func validerVitesse(vitesse int, duplex string) error {
	switch {
	case vitesse == 0 && duplex == "":
		return nil
	case !slices.Contains(vitesses, vitesse):
		return invalide("vitesse %d", vitesse)
	case duplex != "half" && duplex != "full":
		return invalide("duplex %q avec la vitesse %d", duplex, vitesse)
	}
	return nil
}

func validerAdressage(iface, mode string, adresses []string, mtu int) error {
	switch mode {
	case "fixe":
		if len(adresses) == 0 {
			return invalide("%s : adresse fixe sans adresse", iface)
		}
	case "dhcp": // adresses secondaires permises
	case "aucun":
		if len(adresses) > 0 {
			return invalide("%s : adresses sans adressage", iface)
		}
	default:
		return invalide("%s : mode %q", iface, mode)
	}
	vues := map[netip.Addr]bool{}
	for _, a := range adresses {
		p, err := netip.ParsePrefix(a)
		if err != nil || !p.Addr().Is4() || vues[p.Addr()] {
			return invalide("%s : adresse %q", iface, a)
		}
		vues[p.Addr()] = true
	}
	if mtu != 0 && (mtu < mtuMin || mtu > mtuMax) {
		return invalide("%s : MTU %d hors de %d–%d", iface, mtu, mtuMin, mtuMax)
	}
	return nil
}

func dansUnReseau(a netip.Addr, adresses []string) bool {
	for _, x := range adresses {
		if p, err := netip.ParsePrefix(x); err == nil && p.Masked().Contains(a) {
			return true
		}
	}
	return false
}
