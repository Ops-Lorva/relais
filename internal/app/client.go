package app

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// AdresseClient rend l'adresse IP de l'appelant, sans le port.
// X-Forwarded-For n'est lu que si la connexion vient d'un proxy de
// fiables (RELAIS_TRUSTED_PROXIES) : l'adresse retenue est alors la plus à
// droite qui n'est pas elle-même un proxy de confiance. Ailleurs, l'en-tête
// se forge et il est ignoré.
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

// DepuisProxyFiable dit si la connexion vient d'un proxy de fiables, dont
// les en-têtes X-Forwarded-* peuvent être crus.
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

// CleLimite rend la clé de comptage d'un limiteur de débit pour adresse :
// l'adresse IPv4 elle-même, ou le /64 d'une adresse IPv6, qu'un seul
// client peut faire tourner à volonté.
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
