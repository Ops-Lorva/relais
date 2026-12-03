package app

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestAdresseClient(t *testing.T) {
	proxy := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8:ff::/48")}
	for _, c := range []struct {
		nom, distante string
		xff           []string
		fiables       []netip.Prefix
		attendu       string
	}{
		{"sans proxy", "192.0.2.10:5000", nil, nil, "192.0.2.10"},
		{"XFF forgé, aucun proxy fiable", "192.0.2.10:5000", []string{"198.51.100.7"}, nil, "192.0.2.10"},
		{"XFF forgé depuis une adresse non fiable", "192.0.2.10:5000", []string{"198.51.100.7"}, proxy, "192.0.2.10"},
		{"derrière un proxy fiable", "203.0.113.2:5000", []string{"198.51.100.7"}, proxy, "198.51.100.7"},
		{"le plus à droite non fiable", "203.0.113.2:5000", []string{"192.0.2.66, 198.51.100.7, 203.0.113.9"}, proxy, "198.51.100.7"},
		{"plusieurs en-têtes", "203.0.113.2:5000", []string{"192.0.2.66", "198.51.100.8"}, proxy, "198.51.100.8"},
		{"XFF absent", "203.0.113.2:5000", nil, proxy, "203.0.113.2"},
		{"entrée illisible", "203.0.113.2:5000", []string{"198.51.100.7, n'importe quoi"}, proxy, "203.0.113.2"},
		{"tout fiable", "203.0.113.2:5000", []string{"203.0.113.4, 203.0.113.3"}, proxy, "203.0.113.4"},
		{"IPv6", "[2001:db8:ff::1]:5000", []string{"2001:db8:1::5"}, proxy, "2001:db8:1::5"},
		{"IPv4 dans IPv6", "[::ffff:203.0.113.2]:5000", []string{"198.51.100.7"}, proxy, "198.51.100.7"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.distante
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if a := AdresseClient(r, c.fiables); a != c.attendu {
			t.Errorf("%s : %q, attendu %q", c.nom, a, c.attendu)
		}
	}
}

func TestCleLimite(t *testing.T) {
	for adresse, attendu := range map[string]string{
		"192.0.2.10":           "192.0.2.10",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1": "2001:db8:1:2::/64",
		"::ffff:192.0.2.10":    "192.0.2.10",
		"pas une adresse":      "pas une adresse",
	} {
		if c := CleLimite(adresse); c != attendu {
			t.Errorf("%q : %q, attendu %q", adresse, c, attendu)
		}
	}
}
