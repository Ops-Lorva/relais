package outils

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Limites du diagnostic.
const (
	PingMax         = 20
	pingParDefaut   = 4
	delaiResolution = 5 * time.Second
)

// motNom : un libellé de nom d'hôte (lettres, chiffres, tirets, sans
// tiret au début ni à la fin).
var motNom = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?$`)

// verifierHote n'accepte qu'une adresse IP ou un nom d'hôte bien formé :
// rien qui commence par un tiret, aucun espace ni caractère de shell.
func verifierHote(h string) error {
	if a, err := netip.ParseAddr(h); err == nil && a.Zone() == "" {
		return nil
	}
	n := strings.TrimSuffix(h, ".")
	if n == "" || len(n) > 253 {
		return invalide("hôte %q", h)
	}
	for _, m := range strings.Split(n, ".") {
		if !motNom.MatchString(m) {
			return invalide("hôte %q", h)
		}
	}
	return nil
}

// Ping lance ping -n -c n (1 à 20 ; 0 : 4).
func (o *lanceur) Ping(ctx context.Context, cible string, n int) (string, error) {
	if err := verifierHote(cible); err != nil {
		return "", err
	}
	if n == 0 {
		n = pingParDefaut
	}
	if n < 1 || n > PingMax {
		return "", invalide("%d paquets (%d au plus)", n, PingMax)
	}
	return o.diagnostic(ctx, "ping", "ping", "-n", "-c", strconv.Itoa(n), cible)
}

// Traceroute lance traceroute -n -w 2 -q 1 -m 20.
func (o *lanceur) Traceroute(ctx context.Context, cible string) (string, error) {
	if err := verifierHote(cible); err != nil {
		return "", err
	}
	return o.diagnostic(ctx, "traceroute", "traceroute", "-n", "-w", "2", "-q", "1", "-m", "20", cible)
}

// diagnostic lance une commande dont chaque ligne est gardée telle quelle.
func (o *lanceur) diagnostic(ctx context.Context, typ, nom string, args ...string) (string, error) {
	t := o.nouvelleTache(typ)
	fin := func(err error) { t.finir(o.maintenant(), err, nil) }
	if err := o.lancer(ctx, t, nil, fin, nom, args...); err != nil {
		o.oublier(t)
		return "", err
	}
	return t.r.ID, nil
}

// Resoudre interroge le DNS : nom → adresses, ou adresse → noms. serveur
// vide : le résolveur du système ; sinon une adresse parmi les serveurs du
// profil et de secours.
func (o *lanceur) Resoudre(ctx context.Context, nom, serveur string) (Resultat, error) {
	if err := verifierHote(nom); err != nil {
		return Resultat{}, err
	}
	r := &net.Resolver{}
	if serveur != "" {
		a, err := netip.ParseAddr(serveur)
		if err != nil || !ServeurDNSAdmis(o.serveursDNS(), serveur) {
			return Resultat{}, invalide("serveur DNS %q", serveur)
		}
		adresse := netip.AddrPortFrom(a, 53).String()
		r = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, reseau, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, reseau, adresse)
		}}
	}
	t := o.nouvelleTache("dns")
	ctx, annuler := context.WithTimeout(ctx, delaiResolution)
	defer annuler()
	var lignes []string
	var err error
	if a, e := netip.ParseAddr(nom); e == nil {
		lignes, err = r.LookupAddr(ctx, a.String())
	} else {
		var adresses []netip.Addr
		adresses, err = r.LookupNetIP(ctx, "ip", nom)
		for _, a := range adresses {
			lignes = append(lignes, a.Unmap().String())
		}
	}
	for _, l := range lignes {
		t.ajouter(l)
	}
	t.finir(o.maintenant(), err, nil)
	return t.resultat(), nil
}

// ServeurDNSAdmis dit si serveur, une adresse, est l'un des serveurs de
// l (ServeursDNS) : l'outil DNS n'interroge que ceux-là.
func ServeurDNSAdmis(l []string, serveur string) bool {
	a, err := netip.ParseAddr(serveur)
	return err == nil && a.Zone() == "" && contient(l, a)
}

func contient(l []string, a netip.Addr) bool {
	for _, s := range l {
		if b, err := netip.ParseAddr(s); err == nil && b.Unmap() == a.Unmap() {
			return true
		}
	}
	return false
}

// ServeursDNS rend les serveurs du système (/etc/resolv.conf, ceux du
// profil actif posés par NetworkManager) et ceux de secours des réglages
// du hub, remontés au hub pour son formulaire DNS.
func ServeursDNS(dossier string) []string {
	var l []string
	if f, err := os.Open("/etc/resolv.conf"); err == nil {
		s := bufio.NewScanner(f)
		for s.Scan() {
			if c := strings.Fields(s.Text()); len(c) >= 2 && c[0] == "nameserver" {
				l = append(l, c[1])
			}
		}
		f.Close()
	}
	var r agentproto.Reglages
	if b, err := agentclient.LireFichier(filepath.Join(dossier, "reglages.json")); err == nil && json.Unmarshal(b, &r) == nil {
		l = append(l, r.DNSSecours...)
	}
	return l
}
