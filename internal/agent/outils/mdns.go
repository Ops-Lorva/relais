package outils

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Identification through mDNS. After a survey run on a network of the
// box, each host seen receives a DNS question in unicast on its port
// 5353: its host name and, for the most common services, the name under
// which it announces itself (often the model). One packet per host,
// nothing in multicast, no write: this is what a workstation that
// displays its network neighbourhood does.

// servicesMDNS: service types asked, from the most telling to the least.
var servicesMDNS = []string{
	"_axis-video._tcp.local.", "_device-info._tcp.local.", "_printer._tcp.local.", "_ipp._tcp.local.",
	"_workstation._tcp.local.", "_smb._tcp.local.", "_airplay._tcp.local.", "_googlecast._tcp.local.",
	"_hap._tcp.local.", "_rtsp._tcp.local.", "_ssh._tcp.local.", "_https._tcp.local.", "_http._tcp.local.",
}

// attenteMDNS bounds the listening for responses.
const attenteMDNS = 3 * time.Second

// portMDNS: variable for the tests.
var portMDNS uint16 = 5353

// identiteMDNS is what a host says about itself over mDNS.
type identiteMDNS struct {
	Nom         string // host name, without ".local"
	Description string // name of its most telling service, or what another probe read
	Genre       string // genreCamera, genreReseau or ""
	rang        int    // rank of the chosen service in servicesMDNS
}

// questionMDNS builds the question asked of host ip.
func questionMDNS(ip netip.Addr) ([]byte, error) {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{})
	b.EnableCompression()
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	// Unicast response bit (QU), set on the class.
	const classe = dnsmessage.ClassINET | 1<<15
	a := ip.As4()
	inverse := strings.Join([]string{itoa(a[3]), itoa(a[2]), itoa(a[1]), itoa(a[0]), "in-addr.arpa."}, ".")
	for _, n := range append([]string{inverse}, servicesMDNS...) {
		nom, err := dnsmessage.NewName(n)
		if err != nil {
			return nil, err
		}
		if err := b.Question(dnsmessage.Question{Name: nom, Type: dnsmessage.TypePTR, Class: classe}); err != nil {
			return nil, err
		}
	}
	return b.Finish()
}

func itoa(b byte) string {
	if b == 0 {
		return "0"
	}
	var t [3]byte
	k := len(t)
	for ; b > 0; b /= 10 {
		k--
		t[k] = '0' + b%10
	}
	return string(t[k:])
}

// lireMDNS draws host name and description from a response.
func lireMDNS(paquet []byte, id *identiteMDNS) {
	var p dnsmessage.Parser
	if _, err := p.Start(paquet); err != nil {
		return
	}
	if p.SkipAllQuestions() != nil {
		return
	}
	lire := func(suivante func() (dnsmessage.ResourceHeader, error), corps func() (dnsmessage.PTRResource, error), sauter func() error) {
		for {
			h, err := suivante()
			if err != nil {
				return
			}
			if h.Type != dnsmessage.TypePTR {
				if sauter() != nil {
					return
				}
				continue
			}
			r, err := corps()
			if err != nil {
				return
			}
			nom, cible := strings.ToLower(h.Name.String()), r.PTR.String()
			if strings.HasSuffix(nom, ".in-addr.arpa.") {
				if id.Nom == "" {
					id.Nom = strings.TrimSuffix(strings.TrimSuffix(cible, "."), ".local")
				}
				continue
			}
			for rang, s := range servicesMDNS {
				if nom != s || (id.Description != "" && rang >= id.rang) {
					continue
				}
				// "Instance._service._tcp.local.": the instance is the first label, in
				// which a dot is escaped.
				if k := strings.Index(strings.ToLower(cible), "."+s); k > 0 {
					id.Description, id.rang = propre(strings.ReplaceAll(cible[:k], `\`, "")), rang
					if s == "_axis-video._tcp.local." || s == "_rtsp._tcp.local." {
						id.Genre = genreCamera
					}
				}
			}
		}
	}
	lire(p.AnswerHeader, p.PTRResource, p.SkipAnswer)
	lire(p.AdditionalHeader, p.PTRResource, p.SkipAdditional)
}

// propre keeps the printable characters of an announced name, 80 at most.
func propre(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return strings.TrimSpace(s)
}

// identifierMDNS queries the hosts and returns what each one answered.
func identifierMDNS(ctx context.Context, hotes []netip.Addr) map[netip.Addr]identiteMDNS {
	r := map[netip.Addr]identiteMDNS{}
	if len(hotes) == 0 {
		return r
	}
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return r
	}
	defer c.Close()
	attendus := map[netip.Addr]bool{}
	for _, ip := range hotes {
		if !ip.Is4() {
			continue
		}
		q, err := questionMDNS(ip)
		if err != nil {
			continue
		}
		attendus[ip] = true
		c.WriteToUDPAddrPort(q, netip.AddrPortFrom(ip, portMDNS))
		// Two hundred packets per second at most, like the scans.
		select {
		case <-ctx.Done():
			return r
		case <-time.After(5 * time.Millisecond):
		}
	}
	c.SetReadDeadline(time.Now().Add(attenteMDNS))
	tampon := make([]byte, 9000)
	for ctx.Err() == nil {
		n, de, err := c.ReadFromUDPAddrPort(tampon)
		if err != nil {
			break
		}
		ip := de.Addr().Unmap()
		if !attendus[ip] {
			continue
		}
		id := r[ip]
		lireMDNS(tampon[:n], &id)
		if id.Nom != "" || id.Description != "" {
			r[ip] = id
		}
	}
	return r
}

// completerMDNS adds to a scan's hosts what they say about themselves
// over mDNS. Only those whose MAC address the scan read are queried: they
// are on a network of the box.
func (o *lanceur) completerMDNS(ctx context.Context, hotes []Hote) {
	var cibles []netip.Addr
	for _, h := range hotes {
		if a, err := netip.ParseAddr(h.IP); err == nil && h.MAC != "" {
			cibles = append(cibles, a)
		}
	}
	ids := o.mdns(ctx, cibles)
	for k := range hotes {
		a, err := netip.ParseAddr(hotes[k].IP)
		if err != nil {
			continue
		}
		id, ok := ids[a]
		if !ok {
			continue
		}
		if hotes[k].Nom == "" {
			hotes[k].Nom = id.Nom
		}
		hotes[k].Description, hotes[k].Genre = id.Description, id.Genre
	}
}
