package outils

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Identification des hôtes d'un relevé, par le boîtier seul. Après le
// mDNS, trois questions de plus, chacune en unicast, un paquet par hôte,
// rien en multidiffusion et aucune écriture :
//   - la découverte ONVIF (UDP 3702), à laquelle répondent les caméras
//     et encodeurs vidéo : nom et modèle ;
//   - la découverte des caméras Hikvision et de leurs dérivées (UDP
//     37020) : modèle ;
//   - SNMP v2c, communauté « public » (UDP 161) : sysName et sysDescr,
//     donnés par les switches et routeurs qui l'ont laissé ouvert.

// Genres qu'une sonde sait reconnaître.
const (
	genreCamera = "camera"
	genreReseau = "reseau" // répond en SNMP : switch, routeur, onduleur…
)

// sonde est une question posée à chaque hôte sur un port UDP.
type sonde struct {
	port    uint16
	paquet  func() []byte
	lire    func(reponse []byte, id *identiteMDNS)
	attente time.Duration
}

// Ports des sondes : variables pour les tests.
var (
	portONVIF uint16 = 3702
	portSADP  uint16 = 37020
	portSNMP  uint16 = 161
)

func sondes() []sonde {
	return []sonde{
		{portONVIF, paquetONVIF, lireONVIF, 2 * time.Second},
		{portSADP, paquetSADP, lireSADP, 2 * time.Second},
		{portSNMP, paquetSNMP, lireSNMP, 2 * time.Second},
	}
}

// uuid4 rend un identifiant aléatoire au format UUID.
func uuid4() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func paquetONVIF() []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?><e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl"><e:Header><w:MessageID>uuid:` + uuid4() +
		`</w:MessageID><w:To e:mustUnderstand="true">urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To><w:Action e:mustUnderstand="true">http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action></e:Header><e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body></e:Envelope>`)
}

var (
	scopesONVIF = regexp.MustCompile(`(?s)Scopes[^>]*>([^<]*)<`)
	modeleSADP  = regexp.MustCompile(`<DeviceDescription>([^<]+)</DeviceDescription>`)
)

// lireONVIF tire le nom annoncé (« AXIS M4216-LV ») des portées de la
// réponse, à défaut le matériel.
func lireONVIF(reponse []byte, id *identiteMDNS) {
	m := scopesONVIF.FindSubmatch(reponse)
	if m == nil {
		return
	}
	var nom, materiel string
	for _, s := range strings.Fields(string(m[1])) {
		_, reste, ok := strings.Cut(s, "onvif.org/")
		if !ok {
			continue
		}
		genre, valeur, _ := strings.Cut(reste, "/")
		if v, err := url.PathUnescape(valeur); err == nil {
			valeur = v
		}
		switch genre {
		case "name":
			nom = valeur
		case "hardware":
			materiel = valeur
		}
	}
	if nom == "" {
		nom = materiel
	}
	id.Genre = genreCamera
	if nom = propre(nom); nom != "" {
		id.Description = nom
	}
}

func paquetSADP() []byte {
	return []byte(`<?xml version="1.0" encoding="utf-8"?><Probe><Uuid>` + strings.ToUpper(uuid4()) + `</Uuid><Types>inquiry</Types></Probe>`)
}

func lireSADP(reponse []byte, id *identiteMDNS) {
	if !bytes.Contains(reponse, []byte("ProbeMatch")) {
		return
	}
	id.Genre = genreCamera
	if m := modeleSADP.FindSubmatch(reponse); m != nil {
		if v := propre(string(m[1])); v != "" {
			id.Description = v
		}
	}
}

// OID de sysDescr.0 et de sysName.0, encodés.
var (
	oidSysDescr = []byte{0x06, 0x08, 0x2b, 0x06, 0x01, 0x02, 0x01, 0x01, 0x01, 0x00}
	oidSysName  = []byte{0x06, 0x08, 0x2b, 0x06, 0x01, 0x02, 0x01, 0x01, 0x05, 0x00}
)

// paquetSNMP compose une lecture SNMP v2c de sysDescr.0 et sysName.0,
// communauté « public ».
func paquetSNMP() []byte {
	var id [4]byte
	rand.Read(id[:])
	id[0] &= 0x7f
	p := []byte{0x30, 0x37, 0x02, 0x01, 0x01, 0x04, 0x06, 'p', 'u', 'b', 'l', 'i', 'c',
		0xa0, 0x2a, 0x02, 0x04, id[0], id[1], id[2], id[3], 0x02, 0x01, 0x00, 0x02, 0x01, 0x00, 0x30, 0x1c}
	for _, oid := range [][]byte{oidSysDescr, oidSysName} {
		p = append(p, 0x30, 0x0c)
		p = append(p, oid...)
		p = append(p, 0x05, 0x00)
	}
	return p
}

// chaineSNMP rend la chaîne d'octets qui suit l'OID dans la réponse.
func chaineSNMP(reponse, oid []byte) string {
	k := bytes.Index(reponse, oid)
	if k < 0 {
		return ""
	}
	r := reponse[k+len(oid):]
	if len(r) < 2 || r[0] != 0x04 {
		return ""
	}
	n, debut := int(r[1]), 2
	if r[1]&0x80 != 0 {
		octets := int(r[1] & 0x7f)
		if octets == 0 || octets > 2 || len(r) < 2+octets {
			return ""
		}
		n = 0
		for _, b := range r[2 : 2+octets] {
			n = n<<8 | int(b)
		}
		debut = 2 + octets
	}
	if n < 0 || debut+n > len(r) {
		return ""
	}
	return string(r[debut : debut+n])
}

// lireSNMP garde sysName comme nom et la première ligne de sysDescr
// comme description.
func lireSNMP(reponse []byte, id *identiteMDNS) {
	if len(reponse) < 2 || reponse[0] != 0x30 {
		return
	}
	descr, nom := chaineSNMP(reponse, oidSysDescr), chaineSNMP(reponse, oidSysName)
	if descr == "" && nom == "" {
		return
	}
	if id.Genre == "" {
		id.Genre = genreReseau
	}
	if nom = propre(nom); nom != "" && id.Nom == "" {
		id.Nom = nom
	}
	if l, _, _ := strings.Cut(strings.ReplaceAll(descr, "\r", "\n"), "\n"); id.Description == "" {
		id.Description = propre(l)
	}
}

// sonder pose la question d'une sonde à chaque hôte et complète r de ce
// que chacun répond.
func sonder(ctx context.Context, s sonde, hotes []netip.Addr, r map[netip.Addr]identiteMDNS) {
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return
	}
	defer c.Close()
	attendus := map[netip.Addr]bool{}
	for _, ip := range hotes {
		if !ip.Is4() {
			continue
		}
		attendus[ip] = true
		c.WriteToUDPAddrPort(s.paquet(), netip.AddrPortFrom(ip, s.port))
		// Deux cents paquets par seconde au plus, comme les scans.
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
	c.SetReadDeadline(time.Now().Add(s.attente))
	tampon := make([]byte, 65536)
	for ctx.Err() == nil {
		n, de, err := c.ReadFromUDPAddrPort(tampon)
		if err != nil {
			return
		}
		ip := de.Addr().Unmap()
		if !attendus[ip] {
			continue
		}
		id := r[ip]
		s.lire(tampon[:n], &id)
		if id != (identiteMDNS{}) {
			r[ip] = id
		}
	}
}

// identifier interroge les hôtes par toutes les voies du boîtier. Ce que
// dit une caméra d'elle-même par ONVIF ou par la découverte de son
// fabricant passe avant son nom de service mDNS, qui porte souvent des
// suffixes.
func identifier(ctx context.Context, hotes []netip.Addr) map[netip.Addr]identiteMDNS {
	r := identifierMDNS(ctx, hotes)
	autres := map[netip.Addr]identiteMDNS{}
	for _, s := range sondes() {
		sonder(ctx, s, hotes, autres)
	}
	for ip, a := range autres {
		id := r[ip]
		if id.Nom == "" {
			id.Nom = a.Nom
		}
		if a.Description != "" && (a.Genre == genreCamera || id.Description == "") {
			id.Description = a.Description
		}
		if id.Genre == "" {
			id.Genre = a.Genre
		}
		r[ip] = id
	}
	return r
}
