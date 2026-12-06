package agentproto

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Taille de l'écran d'un flux web, en pixels : bornes et valeur par défaut.
const (
	LargeurWebMin, LargeurWebMax       = 640, 1920
	HauteurWebMin, HauteurWebMax       = 480, 1200
	LargeurWebDefaut, HauteurWebDefaut = 1280, 800
)

// CibleWeb rend l'adresse d'une page d'équipement sous sa forme
// canonique, ou faux : « http://192.0.2.10/ », « https://10.0.0.1:8443/x ».
// Une saisie sans schéma (« 10.0.0.1 », « 10.0.0.1:8080/ui ») vaut http.
// Seuls http et https, une adresse littérale privée (AdressePrivee), sans
// identifiants dans l'adresse : aucun nom n'est résolu. Règle unique du
// hub (saisie) et de l'agent (ouverture, puis chaque requête du
// navigateur, HoteWebPermis).
func CibleWeb(saisie string) (string, bool) {
	s := strings.TrimSpace(saisie)
	if s == "" || len(s) > 2048 || strings.ContainsAny(s, " \t\r\n\"<>\\^`{|}") {
		return "", false
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" {
		return "", false
	}
	a, err := netip.ParseAddr(u.Hostname())
	if err != nil || !AdressePrivee(a) {
		return "", false
	}
	hote := a.String()
	if a.Is6() {
		hote = "[" + hote + "]"
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", false
		}
		if !(u.Scheme == "http" && n == 80) && !(u.Scheme == "https" && n == 443) {
			hote = net.JoinHostPort(a.String(), strconv.Itoa(n))
		}
	}
	u.Host = hote
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), true
}

// HoteWebPermis dit si le navigateur d'un flux web peut joindre hote
// (« 192.0.2.10:443 », « [fd00::1]:80 ») : adresse littérale privée, port
// 1 à 65535. Un nom, la boucle locale et Internet sont refusés.
func HoteWebPermis(hote string) (netip.AddrPort, bool) {
	ap, err := netip.ParseAddrPort(hote)
	if err != nil || ap.Port() == 0 || !AdressePrivee(ap.Addr()) {
		return netip.AddrPort{}, false
	}
	return ap, true
}

// TailleWeb ramène une taille d'écran demandée dans les bornes ; 0 ou
// moins donne la taille par défaut.
func TailleWeb(largeur, hauteur int) (int, int) {
	if largeur <= 0 || hauteur <= 0 {
		return LargeurWebDefaut, HauteurWebDefaut
	}
	return min(max(largeur, LargeurWebMin), LargeurWebMax), min(max(hauteur, HauteurWebMin), HauteurWebMax)
}
