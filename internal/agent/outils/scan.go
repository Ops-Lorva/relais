package outils

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"math/bits"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DossierScans is relative to the agent's state folder. The last scan
// serves as the host list (see DernierScan).
const DossierScans = "scans"

// Scan profiles: fixed arguments, never built from the request.
var profilsScan = map[string][]string{
	"decouverte":     {"-sn"},
	"ports-courants": {"-sS", "--top-ports", "100"},
	"ssh-telnet":     {"-sS", "-p", "22,23", "-sV", "--version-light"},
}

// rythmeScan applies to all profiles, on a production network that is
// not ours: -T3, nmap's normal timing, set so as not to depend on its
// default; 200 packets per second at most, i.e. a few tens of kB/s, which
// neither a modest device nor its ARP table notice. A discovery of a /22
// (one ARP probe per address) takes a few seconds; ports-courants on a
// /24 (100 ports per host) about two minutes.
var rythmeScan = []string{"-T3", "--max-rate", "200"}

// liteScanRate replaces rythmeScan on a shared host (NewLite): half the
// rate, the scan shares the host's network with its own service.
var liteScanRate = []string{"-T3", "--max-rate", "100"}

// Maximum size of a target: a /22 in IPv4, as many addresses in IPv6.
const (
	bitsMinV4 = 22
	bitsMinV6 = 128 - (32 - bitsMinV4)
)

// sortieMaxScan bounds the XML kept from a scan.
const sortieMaxScan = 32 << 20

// Scanner runs nmap on a target of a network of the box.
func (o *lanceur) Scanner(ctx context.Context, s Scan) (string, error) {
	profil, ok := profilsScan[s.Profil]
	if !ok {
		return "", invalide("profil %q", s.Profil)
	}
	cible, err := o.verifierCible(s.Cible)
	if err != nil {
		return "", err
	}
	if err := o.reserver(&o.scan); err != nil {
		return "", err
	}
	rate := rythmeScan
	if o.lite {
		rate = liteScanRate
	}
	args := append([]string{"--privileged", "-oX", "-", "--stats-every", "5s"}, rate...)
	args = append(args, profil...)
	args = append(args, cible.String())

	t := o.nouvelleTache("scan")
	var xmlBrut bytes.Buffer
	ligne := func(l string) {
		if xmlBrut.Len()+len(l) < sortieMaxScan {
			xmlBrut.WriteString(l)
			xmlBrut.WriteByte('\n')
		}
		if p, ok := progression(l); ok {
			t.ajouter(p)
		}
	}
	fin := func(err error) {
		defer o.liberer(&o.scan)
		hotes, _ := lireScan(bytes.NewReader(xmlBrut.Bytes()))
		if err == nil {
			// Own context: the request's has already returned.
			c, annuler := context.WithTimeout(context.Background(), 2*time.Minute)
			o.completerMDNS(c, hotes)
			annuler()
		}
		for _, h := range hotes {
			t.ajouter(h.ligne())
		}
		fichier, errEcrire := o.garderScan(xmlBrut.Bytes())
		if err == nil {
			err = errEcrire
		}
		t.finir(o.maintenant(), err, func(r *Resultat) {
			r.Hotes = hotes
			r.Fichier = fichier
		})
	}
	if err := o.lancer(ctx, t, ligne, fin, "nmap", args...); err != nil {
		o.oublier(t)
		o.liberer(&o.scan)
		return "", err
	}
	o.occuper(&o.scan, t.r.ID)
	return t.r.ID, nil
}

// garderScan writes the XML into scans/, without overwriting; "" if it
// is empty.
func (o *lanceur) garderScan(b []byte) (string, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return "", nil
	}
	dossier := filepath.Join(o.dossier, DossierScans)
	if err := os.MkdirAll(dossier, 0o750); err != nil {
		return "", err
	}
	nom, err := nomLibre(dossier, o.maintenant().Format("20060102-150405"), ".xml")
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(filepath.Join(dossier, nom), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return "", err
	}
	return nom, f.Close()
}

// verifierCible only accepts an address or a CIDR network, a /22 at
// most, contained in a connected or routed network, or private and
// reachable through the default gateway; returns the normalised network.
func (o *lanceur) verifierCible(cible string) (netip.Prefix, error) {
	var p netip.Prefix
	var err error
	if strings.Contains(cible, "/") {
		p, err = netip.ParsePrefix(cible)
	} else {
		var a netip.Addr
		a, err = netip.ParseAddr(cible)
		if err == nil && a.Zone() != "" {
			err = fmt.Errorf("zone")
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if err != nil || !p.IsValid() || p.Addr().Is4In6() {
		return netip.Prefix{}, invalide("cible %q", cible)
	}
	p = p.Masked()
	if (p.Addr().Is4() && p.Bits() < bitsMinV4) || (p.Addr().Is6() && p.Bits() < bitsMinV6) {
		return netip.Prefix{}, ErrCibleTropLarge
	}
	reseaux, err := o.reseaux()
	if err != nil {
		return netip.Prefix{}, err
	}
	for _, n := range reseaux {
		if n.Bits() > 0 && n.Bits() <= p.Bits() && n.Contains(p.Addr()) {
			return p, nil
		}
	}
	// A private network reachable through the default gateway: the client's
	// site behind its router. Never a public address, nor what goes into a
	// tunnel or the management Wi‑Fi.
	if defaut, interdits := o.routes(); defaut && p.Addr().Is4() && p.Addr().IsPrivate() {
		for _, n := range interdits {
			if n.Overlaps(p) {
				return netip.Prefix{}, ErrHorsReseau
			}
		}
		return p, nil
	}
	return netip.Prefix{}, ErrHorsReseau
}

// routesSysteme says whether a default route goes out through a scannable
// interface, and returns the networks of the interfaces that are not
// (tunnels, management Wi‑Fi): addresses and routes.
func routesSysteme() (bool, []netip.Prefix) { return routesFor(scannable) }

// routesFor is routesSysteme with ok deciding which interfaces are
// scannable.
func routesFor(ok func(string) bool) (bool, []netip.Prefix) {
	var interdits []netip.Prefix
	if l, err := net.Interfaces(); err == nil {
		for _, i := range l {
			if ok(i.Name) {
				continue
			}
			adresses, _ := i.Addrs()
			for _, a := range adresses {
				if n, ok := a.(*net.IPNet); ok {
					if p, err := netip.ParsePrefix(n.String()); err == nil {
						interdits = append(interdits, p.Masked())
					}
				}
			}
		}
	}
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return false, interdits
	}
	defer f.Close()
	defaut, l := routesHorsScanFor(f, ok)
	return defaut, append(interdits, l...)
}

// routesHorsScan reads /proc/net/route: presence of a default route on a
// scannable interface, and networks routed by the other interfaces.
func routesHorsScan(r io.Reader) (bool, []netip.Prefix) { return routesHorsScanFor(r, scannable) }

// routesHorsScanFor is routesHorsScan with ok deciding which interfaces
// are scannable.
func routesHorsScanFor(r io.Reader, ok func(string) bool) (bool, []netip.Prefix) {
	defaut := false
	var l []netip.Prefix
	for _, x := range lireRoutes(r) {
		switch {
		case ok(x.iface) && x.p.Bits() == 0:
			defaut = true
		case !ok(x.iface) && x.p.Bits() > 0:
			l = append(l, x.p)
		}
	}
	return defaut, l
}

// reseauxSysteme returns the networks of the interfaces (outside lo and
// relais0) and the kernel routes, set by the active profile.
func reseauxSysteme() ([]netip.Prefix, error) { return reseauxFor(scannable) }

// reseauxFor is reseauxSysteme with ok deciding which interfaces are
// scannable.
func reseauxFor(ok func(string) bool) ([]netip.Prefix, error) {
	l, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var r []netip.Prefix
	for _, i := range l {
		if !ok(i.Name) {
			continue
		}
		adresses, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range adresses {
			if n, ok := a.(*net.IPNet); ok {
				if p, err := netip.ParsePrefix(n.String()); err == nil {
					r = append(r, p.Masked())
				}
			}
		}
	}
	if f, err := os.Open("/proc/net/route"); err == nil {
		defer f.Close()
		r = append(r, routesNoyauFor(f, ok)...)
	}
	return r, nil
}

// routesNoyau reads /proc/net/route: routed networks, excluding the
// default route, tunnels and management Wi‑Fi.
func routesNoyau(r io.Reader) []netip.Prefix { return routesNoyauFor(r, scannable) }

// routesNoyauFor is routesNoyau with ok deciding which interfaces are
// scannable.
func routesNoyauFor(r io.Reader, ok func(string) bool) []netip.Prefix {
	var l []netip.Prefix
	for _, x := range lireRoutes(r) {
		if ok(x.iface) && x.p.Bits() > 0 {
			l = append(l, x.p)
		}
	}
	return l
}

type route struct {
	iface string
	p     netip.Prefix
}

// lireRoutes reads all the IPv4 routes of /proc/net/route, default route
// included (0-bit network).
func lireRoutes(r io.Reader) []route {
	var l []route
	s := bufio.NewScanner(r)
	s.Scan() // header
	for s.Scan() {
		c := strings.Fields(s.Text())
		if len(c) < 8 {
			continue
		}
		dest, err1 := hex.DecodeString(c[1])
		masque, err2 := hex.DecodeString(c[7])
		if err1 != nil || err2 != nil || len(dest) != 4 || len(masque) != 4 {
			continue
		}
		// Values in host order, little-endian on all our targets (arm64, armhf,
		// amd64): network bytes reversed.
		m := binary.LittleEndian.Uint32(masque)
		n := bits.OnesCount32(m)
		if n > 0 && m != ^uint32(0)<<(32-n) {
			continue
		}
		a := netip.AddrFrom4([4]byte{dest[3], dest[2], dest[1], dest[0]})
		l = append(l, route{c[0], netip.PrefixFrom(a, n).Masked()})
	}
	return l
}

// progression translates an nmap <taskprogress> into a readable line.
func progression(l string) (string, bool) {
	l = strings.TrimSpace(l)
	if !strings.HasPrefix(l, "<taskprogress ") {
		return "", false
	}
	var p struct {
		Tache       string  `xml:"task,attr"`
		Pourcentage float64 `xml:"percent,attr"`
	}
	if xml.Unmarshal([]byte(l), &p) != nil {
		return "", false
	}
	return fmt.Sprintf("%.0f %% (%s)", p.Pourcentage, p.Tache), true
}

// Elements of nmap's XML useful here.
type hoteXML struct {
	Etat struct {
		Etat string `xml:"state,attr"`
	} `xml:"status"`
	Adresses []struct {
		Adresse   string `xml:"addr,attr"`
		Type      string `xml:"addrtype,attr"`
		Fabricant string `xml:"vendor,attr"`
	} `xml:"address"`
	Noms []struct {
		Nom string `xml:"name,attr"`
	} `xml:"hostnames>hostname"`
	Ports []struct {
		Numero int `xml:"portid,attr"`
		Etat   struct {
			Etat string `xml:"state,attr"`
		} `xml:"state"`
		Service struct {
			Produit string `xml:"product,attr"`
			Version string `xml:"version,attr"`
		} `xml:"service"`
	} `xml:"ports>port"`
}

// lireScan returns the active hosts of nmap's XML, even truncated (scan
// stopped): each complete <host> is kept.
func lireScan(r io.Reader) ([]Hote, error) {
	d := xml.NewDecoder(r)
	d.Strict = false
	var hotes []Hote
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return hotes, nil
		}
		if err != nil {
			return hotes, err
		}
		debut, ok := tok.(xml.StartElement)
		if !ok || debut.Name.Local != "host" {
			continue
		}
		var h hoteXML
		if err := d.DecodeElement(&h, &debut); err != nil {
			return hotes, err
		}
		if h.Etat.Etat != "up" {
			continue
		}
		hotes = append(hotes, h.hote())
	}
}

func (h hoteXML) hote() Hote {
	var r Hote
	for _, a := range h.Adresses {
		switch a.Type {
		case "ipv4", "ipv6":
			if r.IP == "" {
				r.IP = a.Adresse
			}
		case "mac":
			r.MAC, r.Fabricant = a.Adresse, a.Fabricant
		}
	}
	if len(h.Noms) > 0 {
		r.Nom = h.Noms[0].Nom
	}
	var bannieres []string
	for _, p := range h.Ports {
		if p.Etat.Etat != "open" {
			continue
		}
		r.Ports = append(r.Ports, p.Numero)
		if b := strings.TrimSpace(p.Service.Produit + " " + p.Service.Version); b != "" {
			bannieres = append(bannieres, strconv.Itoa(p.Numero)+" "+b)
		}
	}
	r.Banniere = strings.Join(bannieres, " ; ")
	return r
}

// ligne summarises a host on one line.
func (h Hote) ligne() string {
	c := []string{h.IP}
	if h.Nom != "" {
		c = append(c, h.Nom)
	}
	if h.MAC != "" {
		m := h.MAC
		if h.Fabricant != "" {
			m += " (" + h.Fabricant + ")"
		}
		c = append(c, m)
	}
	if len(h.Ports) > 0 {
		p := make([]string, len(h.Ports))
		for i, n := range h.Ports {
			p[i] = strconv.Itoa(n)
		}
		c = append(c, strings.Join(p, ","))
	}
	return strings.Join(c, " ")
}

// scansGardes: number of scans reread from disk by Liste.
const scansGardes = 20

// scansSurDisque rereads the last kept scans, from the most recent to the
// oldest.
func scansSurDisque(dossier string) []Resultat {
	entrees, _ := os.ReadDir(filepath.Join(dossier, DossierScans))
	var noms []string
	for _, e := range entrees {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".xml") {
			noms = append(noms, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(noms)))
	if len(noms) > scansGardes {
		noms = noms[:scansGardes]
	}
	var l []Resultat
	for _, nom := range noms {
		if r, ok := lireScanGarde(dossier, nom); ok {
			l = append(l, r)
		}
	}
	return l
}

func lireScanGarde(dossier, nom string) (Resultat, bool) {
	chemin := filepath.Join(dossier, DossierScans, nom)
	f, err := os.Open(chemin)
	if err != nil {
		return Resultat{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Resultat{}, false
	}
	hotes, _ := lireScan(io.LimitReader(f, sortieMaxScan))
	return Resultat{ID: DossierScans + "/" + nom, Type: "scan", Fichier: nom, Hotes: hotes,
		Debut: info.ModTime().Unix(), Fin: info.ModTime().Unix()}, true
}

// DernierScan returns the most recent scan kept under dossier: the list
// of hosts known to the box.
func DernierScan(dossier string) (Resultat, bool) {
	l := scansSurDisque(dossier)
	if len(l) == 0 {
		return Resultat{}, false
	}
	return l[0], true
}
