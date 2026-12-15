package agentproto

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Screen size of a web stream, in pixels: bounds and default value.
const (
	LargeurWebMin, LargeurWebMax       = 640, 1920
	HauteurWebMin, HauteurWebMax       = 480, 1200
	LargeurWebDefaut, HauteurWebDefaut = 1280, 800
)

// CibleWeb returns the address of a page in its canonical form, or false:
// "http://192.0.2.10/", "https://10.0.0.1:8443/x". An input without a
// scheme ("10.0.0.1", "10.0.0.1:8080/ui") means http. Only http and
// https, a literal address the box may reach (AdresseJoignable: private
// or public, the box's routing decides), without credentials in the
// address: no name is resolved. Single rule for the hub (input) and the
// agent (opening, then each request of the browser, HoteWebPermis).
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
	if err != nil || !AdresseJoignable(a) {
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

// HoteWebPermis says whether the browser of a web stream may reach hote
// ("192.0.2.10:443", "[fd00::1]:80"): literal address (AdresseJoignable),
// port 1 to 65535. A name, loopback and link-local are refused.
func HoteWebPermis(hote string) (netip.AddrPort, bool) {
	ap, err := netip.ParseAddrPort(hote)
	if err != nil || ap.Port() == 0 || !AdresseJoignable(ap.Addr()) {
		return netip.AddrPort{}, false
	}
	return ap, true
}

// TailleWeb brings a requested screen size within the bounds; 0 or less
// gives the default size.
func TailleWeb(largeur, hauteur int) (int, int) {
	if largeur <= 0 || hauteur <= 0 {
		return LargeurWebDefaut, HauteurWebDefaut
	}
	return min(max(largeur, LargeurWebMin), LargeurWebMax), min(max(hauteur, HauteurWebMin), HauteurWebMax)
}
