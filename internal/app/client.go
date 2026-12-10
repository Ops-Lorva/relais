package app

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// AdresseClient returns the caller's IP address, without the port.
// X-Forwarded-For is only read if the connection comes from a trusted
// proxy (RELAIS_TRUSTED_PROXIES): the address kept is then the rightmost
// one that is not itself a trusted proxy. Elsewhere, the header can be
// forged and it is ignored.
func AdresseClient(r *http.Request, fiables []netip.Prefix) string {
	hote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		hote = r.RemoteAddr
	}
	a, err := netip.ParseAddr(hote)
	if err != nil {
		return hote
	}
	a = a.Unmap()
	if !fiable(a, fiables) {
		return a.String()
	}
	var sauts []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		sauts = append(sauts, strings.Split(v, ",")...)
	}
	for i := len(sauts) - 1; i >= 0; i-- {
		s, err := netip.ParseAddr(strings.TrimSpace(sauts[i]))
		if err != nil {
			break
		}
		a = s.Unmap()
		if !fiable(a, fiables) {
			break
		}
	}
	return a.String()
}

// DepuisProxyFiable says whether the connection comes from a trusted
// proxy, whose X-Forwarded-* headers can be believed.
func DepuisProxyFiable(r *http.Request, fiables []netip.Prefix) bool {
	hote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		hote = r.RemoteAddr
	}
	a, err := netip.ParseAddr(hote)
	return err == nil && fiable(a.Unmap(), fiables)
}

func fiable(a netip.Addr, fiables []netip.Prefix) bool {
	for _, p := range fiables {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// CleLimite returns the counting key of a rate limiter for adresse: the
// IPv4 address itself, or the /64 of an IPv6 address, which a single
// client can rotate at will.
func CleLimite(adresse string) string {
	a, err := netip.ParseAddr(adresse)
	if err != nil {
		return adresse
	}
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, _ := a.Prefix(64)
	return p.String()
}
