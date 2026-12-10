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

// Identification of a survey's hosts, by the box alone. After mDNS, three
// more questions, each in unicast, one packet per host, nothing in
// multicast and no write:
//   - ONVIF discovery (UDP 3702), which cameras and video encoders
//     answer: name and model;
//   - discovery of Hikvision cameras and their derivatives (UDP 37020):
//     model;
//   - SNMP v2c, community "public" (UDP 161): sysName and sysDescr, given
//     by the switches and routers that left it open.

// Kinds a probe can recognise.
const (
	genreCamera = "camera"
	genreReseau = "reseau" // answers SNMP: switch, router, UPS…
)

// sonde is a question asked of each host on a UDP port.
type sonde struct {
	port    uint16
	paquet  func() []byte
	lire    func(reponse []byte, id *identiteMDNS)
	attente time.Duration
}

// Probe ports: variables for the tests.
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

// uuid4 returns a random identifier in UUID format.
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

// lireONVIF draws the announced name ("AXIS M4216-LV") from the scopes of
// the response, failing that the hardware.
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

// OIDs of sysDescr.0 and sysName.0, encoded.
var (
	oidSysDescr = []byte{0x06, 0x08, 0x2b, 0x06, 0x01, 0x02, 0x01, 0x01, 0x01, 0x00}
	oidSysName  = []byte{0x06, 0x08, 0x2b, 0x06, 0x01, 0x02, 0x01, 0x01, 0x05, 0x00}
)

// paquetSNMP builds an SNMP v2c read of sysDescr.0 and sysName.0,
// community "public".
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

// chaineSNMP returns the octet string that follows the OID in the
// response.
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

// lireSNMP keeps sysName as the name and the first line of sysDescr as
// the description.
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

// sonder asks a probe's question of each host and completes r with what
// each one answers.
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
		// Two hundred packets per second at most, like the scans.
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

// identifier queries the hosts through all of the box's channels. What a
// camera says about itself through ONVIF or its manufacturer's discovery
// takes precedence over its mDNS service name, which often carries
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
