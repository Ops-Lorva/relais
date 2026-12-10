// Package lldp passively listens to the LLDP and CDP announcements
// received on the box's network port, to show the neighbouring switch
// and port. No frame is ever sent. Each announcement lives for the time
// it announces (LLDP TTL, CDP holdtime).
package lldp

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"
	"unicode"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Annonce is a neighbour read from a frame.
type Annonce struct {
	Voisin agentproto.Voisin
	Duree  time.Duration // 0: the neighbour is leaving (LLDP)
	Cle    string        // identifies the neighbour and its port between two announcements
}

// ErrTrame: frame neither LLDP nor CDP, or incomplete.
var ErrTrame = errors.New("lldp : trame illisible")

const (
	enTeteEthernet = 14
	typeLLDP       = 0x88cc
	typeVLAN       = 0x8100
	longueurTexte  = 200 // beyond this, the announced texts are cut
)

// Lire decodes an LLDP or CDP Ethernet frame.
func Lire(b []byte) (Annonce, error) {
	if len(b) < enTeteEthernet {
		return Annonce{}, ErrTrame
	}
	typ := binary.BigEndian.Uint16(b[12:14])
	corps := b[enTeteEthernet:]
	if typ == typeVLAN && len(corps) >= 4 {
		typ = binary.BigEndian.Uint16(corps[2:4])
		corps = corps[4:]
	}
	switch {
	case typ == typeLLDP:
		return lireLLDP(corps)
	case typ <= 1500 && [6]byte(b[0:6]) == macCDP:
		return lireCDP(corps, int(typ))
	}
	return Annonce{}, ErrTrame
}

// Useful LLDP TLVs (IEEE 802.1AB).
const (
	tlvFin          = 0
	tlvChassis      = 1
	tlvPort         = 2
	tlvTTL          = 3
	tlvDescPort     = 4
	tlvNom          = 5
	tlvDescSysteme  = 6
	tlvCapacites    = 7
	tlvAdresseGest  = 8
	sousTypeMAC     = 4 // chassis
	sousTypeAdresse = 5 // chassis
	sousTypePortMAC = 3
)

// LLDP capabilities, in bit order.
var capacitesLLDP = []string{"other", "repeater", "bridge", "wlan-ap", "router", "telephone", "docsis", "station"}

func lireLLDP(b []byte) (Annonce, error) {
	var (
		chassis, port, descPort string
		portMAC, ttlVu          bool
		a                       = Annonce{Voisin: agentproto.Voisin{Protocole: "lldp"}}
	)
	for len(b) >= 2 {
		h := binary.BigEndian.Uint16(b)
		t, n := int(h>>9), int(h&0x1ff)
		if len(b) < 2+n {
			return Annonce{}, ErrTrame
		}
		v := b[2 : 2+n]
		b = b[2+n:]
		switch t {
		case tlvFin:
			b = nil
		case tlvChassis:
			if n < 2 {
				return Annonce{}, ErrTrame
			}
			chassis = identifiant(v[0] == sousTypeMAC, v[0] == sousTypeAdresse, v[1:])
		case tlvPort:
			if n < 2 {
				return Annonce{}, ErrTrame
			}
			portMAC = v[0] == sousTypePortMAC
			port = identifiant(portMAC, false, v[1:])
		case tlvTTL:
			if n < 2 {
				return Annonce{}, ErrTrame
			}
			a.Duree = time.Duration(binary.BigEndian.Uint16(v)) * time.Second
			ttlVu = true
		case tlvDescPort:
			descPort = texte(v)
		case tlvNom:
			a.Voisin.Nom = texte(v)
		case tlvDescSysteme:
			a.Voisin.Modele = texte(v)
		case tlvCapacites:
			if n >= 4 {
				a.Voisin.Capacites = capacites(uint32(binary.BigEndian.Uint16(v[2:4])), capacitesLLDP)
			}
		case tlvAdresseGest:
			if a.Voisin.Adresse == "" && n >= 2 && int(v[0]) >= 1 && int(v[0]) < n {
				a.Voisin.Adresse = adresseIANA(v[1], v[2:1+int(v[0])])
			}
		}
	}
	// Chassis, port and TTL are mandatory.
	if chassis == "" || port == "" || !ttlVu {
		return Annonce{}, ErrTrame
	}
	if a.Voisin.Nom == "" {
		a.Voisin.Nom = chassis
	}
	a.Voisin.Port = port
	if portMAC && descPort != "" {
		a.Voisin.Port = descPort
	}
	a.Cle = "lldp " + chassis + " " + port
	return a, nil
}

// identifiant returns a readable chassis or port identifier.
func identifiant(mac, adresse bool, v []byte) string {
	switch {
	case mac && len(v) == 6:
		return net.HardwareAddr(v).String()
	case adresse && len(v) > 1:
		return adresseIANA(v[0], v[1:])
	}
	return texte(v)
}

// adresseIANA returns an IPv4 (1) or IPv6 (2) address, "" otherwise.
func adresseIANA(famille byte, v []byte) string {
	if (famille == 1 && len(v) == 4) || (famille == 2 && len(v) == 16) {
		if a, ok := netip.AddrFromSlice(v); ok {
			return a.String()
		}
	}
	return ""
}

// texte returns the first line of an announced text, without control
// characters, cut at longueurTexte.
func texte(v []byte) string {
	s := strings.ToValidUTF8(string(v), "?")
	s, _, _ = strings.Cut(s, "\n")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > longueurTexte {
		s = string(r[:longueurTexte])
	}
	return s
}

// capacites returns the names of the bits set, separated by commas.
func capacites(bits uint32, noms []string) string {
	var l []string
	for i, n := range noms {
		if bits&(1<<i) != 0 && (len(l) == 0 || l[len(l)-1] != n) {
			l = append(l, n)
		}
	}
	return strings.Join(l, ",")
}
