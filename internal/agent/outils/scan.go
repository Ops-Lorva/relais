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

// DossierScans est relatif au dossier d'état de l'agent. Le dernier scan
// sert de liste d'hôtes (voir DernierScan).
const DossierScans = "scans"

// Profils de scan : arguments fixes, jamais composés à partir de la
// demande.
var profilsScan = map[string][]string{
	"decouverte":     {"-sn"},
	"ports-courants": {"-sS", "--top-ports", "100"},
	"ssh-telnet":     {"-sS", "-p", "22,23", "-sV", "--version-light"},
}

// rythmeScan s'applique à tous les profils, sur un réseau de production
// qui n'est pas le nôtre : -T3, le rythme normal de nmap, posé pour ne
// pas dépendre de son défaut ; 200 paquets par seconde au plus, soit
// quelques dizaines de ko/s, que ni un équipement modeste ni sa table ARP
// ne remarquent. Une découverte d'un /22 (une sonde ARP par adresse) tient
// en quelques secondes ; ports-courants sur un /24 (100 ports par hôte) en
// deux minutes environ.
var rythmeScan = []string{"-T3", "--max-rate", "200"}

// Taille maximale d'une cible : un /22 en IPv4, autant d'adresses en IPv6.
const (
	bitsMinV4 = 22
	bitsMinV6 = 128 - (32 - bitsMinV4)
)

// sortieMaxScan borne le XML gardé d'un scan.
const sortieMaxScan = 32 << 20

// Scanner lance nmap sur une cible d'un réseau du boîtier.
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
	args := append([]string{"--privileged", "-oX", "-", "--stats-every", "5s"}, rythmeScan...)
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
			// Contexte propre : celui de la demande est déjà rendu.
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

// garderScan écrit le XML dans scans/, sans écraser ; "" s'il est vide.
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

// verifierCible n'accepte qu'une adresse ou un réseau CIDR, d'un /22 au
// plus, contenu dans un réseau connecté ou routé, ou privé et joignable
// par la passerelle par défaut ; rend le réseau normalisé.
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
	// Un réseau privé joignable par la passerelle par défaut : le site du
	// client derrière son routeur. Jamais une adresse publique, ni ce qui
	// part dans un tunnel ou le Wi‑Fi de gestion.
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

// routesSysteme dit si une route par défaut sort par une interface
// scannable, et rend les réseaux des interfaces qui ne le sont pas
// (tunnels, Wi‑Fi de gestion) : adresses et routes.
func routesSysteme() (bool, []netip.Prefix) {
	var interdits []netip.Prefix
	if l, err := net.Interfaces(); err == nil {
		for _, i := range l {
			if scannable(i.Name) {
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
	defaut, l := routesHorsScan(f)
	return defaut, append(interdits, l...)
}

// routesHorsScan lit /proc/net/route : présence d'une route par défaut sur
// une interface scannable, et réseaux routés par les autres interfaces.
func routesHorsScan(r io.Reader) (bool, []netip.Prefix) {
	defaut := false
	var l []netip.Prefix
	for _, x := range lireRoutes(r) {
		switch {
		case scannable(x.iface) && x.p.Bits() == 0:
			defaut = true
		case !scannable(x.iface) && x.p.Bits() > 0:
			l = append(l, x.p)
		}
	}
	return defaut, l
}

// reseauxSysteme rend les réseaux des interfaces (hors lo et relais0) et
// les routes du noyau, posées par le profil actif.
func reseauxSysteme() ([]netip.Prefix, error) {
	l, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var r []netip.Prefix
	for _, i := range l {
		if !scannable(i.Name) {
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
		r = append(r, routesNoyau(f)...)
	}
	return r, nil
}

// routesNoyau lit /proc/net/route : réseaux routés, hors route par défaut,
// tunnels et Wi‑Fi de gestion.
func routesNoyau(r io.Reader) []netip.Prefix {
	var l []netip.Prefix
	for _, x := range lireRoutes(r) {
		if scannable(x.iface) && x.p.Bits() > 0 {
			l = append(l, x.p)
		}
	}
	return l
}

type route struct {
	iface string
	p     netip.Prefix
}

// lireRoutes lit toutes les routes IPv4 de /proc/net/route, route par
// défaut comprise (réseau de 0 bit).
func lireRoutes(r io.Reader) []route {
	var l []route
	s := bufio.NewScanner(r)
	s.Scan() // en-tête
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
		// Valeurs en ordre de l'hôte, petit-boutiste sur toutes nos
		// cibles (arm64, armhf, amd64) : octets réseau à l'envers.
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

// progression traduit un <taskprogress> de nmap en ligne lisible.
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

// Éléments du XML de nmap utiles ici.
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

// lireScan rend les hôtes actifs du XML de nmap, même tronqué (scan
// arrêté) : chaque <host> complet est gardé.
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

// ligne résume un hôte sur une ligne.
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

// scansGardes : nombre de scans relus depuis le disque par Liste.
const scansGardes = 20

// scansSurDisque relit les derniers scans gardés, du plus récent au plus
// ancien.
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

// DernierScan rend le scan le plus récent gardé sous dossier : la liste
// d'hôtes connue du boîtier.
func DernierScan(dossier string) (Resultat, bool) {
	l := scansSurDisque(dossier)
	if len(l) == 0 {
		return Resultat{}, false
	}
	return l[0], true
}
