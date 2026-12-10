package lldp

import (
	"bytes"
	"encoding/binary"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// macCDP is the multicast address of CDP announcements.
var macCDP = [6]byte{0x01, 0x00, 0x0c, 0xcc, 0xcc, 0xcc}

// LLC/SNAP header of a CDP frame: Cisco OUI, type 0x2000.
var snapCDP = []byte{0xaa, 0xaa, 0x03, 0x00, 0x00, 0x0c, 0x20, 0x00}

// Useful CDP TLVs.
const (
	cdpNom         = 0x0001
	cdpAdresses    = 0x0002
	cdpPort        = 0x0003
	cdpCapacites   = 0x0004
	cdpPlateforme  = 0x0006
	cdpAdresseGest = 0x0016
)

// CDP capabilities, in bit order.
var capacitesCDP = []string{"router", "bridge", "bridge", "switch", "host", "igmp", "repeater", "telephone"}

// lireCDP reads an 802.3 frame of which longueur bytes follow the header.
func lireCDP(b []byte, longueur int) (Annonce, error) {
	if longueur < len(b) {
		b = b[:longueur] // Ethernet padding
	}
	if !bytes.HasPrefix(b, snapCDP) {
		return Annonce{}, ErrTrame
	}
	b = b[len(snapCDP):]
	// Version, holdtime, checksum (not verified: nothing is decided on the
	// strength of an announcement).
	if len(b) < 4 || (b[0] != 1 && b[0] != 2) {
		return Annonce{}, ErrTrame
	}
	a := Annonce{Voisin: agentproto.Voisin{Protocole: "cdp"}, Duree: time.Duration(b[1]) * time.Second}
	var adresse string
	for b = b[4:]; len(b) >= 4; {
		t, n := binary.BigEndian.Uint16(b), int(binary.BigEndian.Uint16(b[2:]))
		if n < 4 || n > len(b) {
			break // truncated: what precedes is still read
		}
		v := b[4:n]
		b = b[n:]
		switch t {
		case cdpNom:
			a.Voisin.Nom = texte(v)
		case cdpPort:
			a.Voisin.Port = texte(v)
		case cdpPlateforme:
			a.Voisin.Modele = texte(v)
		case cdpCapacites:
			if len(v) >= 4 {
				a.Voisin.Capacites = capacites(binary.BigEndian.Uint32(v), capacitesCDP)
			}
		case cdpAdresseGest:
			if s := adresseCDP(v); s != "" {
				a.Voisin.Adresse = s
			}
		case cdpAdresses:
			adresse = adresseCDP(v)
		}
	}
	if a.Voisin.Nom == "" {
		return Annonce{}, ErrTrame
	}
	if a.Voisin.Adresse == "" {
		a.Voisin.Adresse = adresse
	}
	a.Cle = "cdp " + a.Voisin.Nom + " " + a.Voisin.Port
	return a, nil
}

// adresseCDP returns the first IPv4 address of a list of CDP addresses.
func adresseCDP(v []byte) string {
	if len(v) < 4 {
		return ""
	}
	nombre := binary.BigEndian.Uint32(v)
	v = v[4:]
	for i := uint32(0); i < nombre && len(v) >= 2; i++ {
		typ, lp := v[0], int(v[1])
		if len(v) < 2+lp+2 {
			return ""
		}
		proto := v[2 : 2+lp]
		la := int(binary.BigEndian.Uint16(v[2+lp:]))
		v = v[2+lp+2:]
		if len(v) < la {
			return ""
		}
		adr := v[:la]
		v = v[la:]
		// NLPID 0xCC : IPv4.
		if typ == 1 && len(proto) == 1 && proto[0] == 0xcc {
			if s := adresseIANA(1, adr); s != "" {
				return s
			}
		}
	}
	return ""
}
