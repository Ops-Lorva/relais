package outils

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Identification par mDNS. Après un relevé mené sur un réseau du boîtier,
// chaque hôte vu reçoit une question DNS en unicast sur son port 5353 :
// son nom d'hôte et, pour les services les plus courants, le nom sous
// lequel il s'annonce (souvent le modèle). Un paquet par hôte, rien en
// multidiffusion, aucune écriture : c'est ce que fait un poste qui
// affiche son voisinage réseau.

// servicesMDNS : types de service demandés, du plus parlant au moins.
var servicesMDNS = []string{
	"_axis-video._tcp.local.", "_device-info._tcp.local.", "_printer._tcp.local.", "_ipp._tcp.local.",
	"_workstation._tcp.local.", "_smb._tcp.local.", "_airplay._tcp.local.", "_googlecast._tcp.local.",
	"_hap._tcp.local.", "_rtsp._tcp.local.", "_ssh._tcp.local.", "_https._tcp.local.", "_http._tcp.local.",
}

// attenteMDNS borne l'écoute des réponses.
const attenteMDNS = 3 * time.Second

// portMDNS : variable pour les tests.
var portMDNS uint16 = 5353

// identiteMDNS est ce qu'un hôte dit de lui en mDNS.
type identiteMDNS struct {
	Nom         string // nom d'hôte, sans « .local »
	Description string // nom de son service le plus parlant, ou ce qu'une autre sonde a lu
	Genre       string // genreCamera, genreReseau ou ""
	rang        int    // rang du service retenu dans servicesMDNS
}

// questionMDNS compose la question posée à l'hôte ip.
func questionMDNS(ip netip.Addr) ([]byte, error) {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{})
	b.EnableCompression()
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	// Bit de réponse en unicast (QU), posé sur la classe.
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

// lireMDNS tire nom d'hôte et description d'une réponse.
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
				// « Instance._service._tcp.local. » : l'instance est la
				// première étiquette, où un point est échappé.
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

// propre garde d'un nom annoncé ses caractères imprimables, 80 au plus.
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

// identifierMDNS interroge les hôtes et rend ce que chacun a répondu.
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
		// Deux cents paquets par seconde au plus, comme les scans.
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

// completerMDNS ajoute aux hôtes d'un scan ce qu'ils disent d'eux en
// mDNS. Seuls ceux dont le scan a lu l'adresse MAC sont interrogés : ils
// sont sur un réseau du boîtier.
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
