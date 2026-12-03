package main

import (
	"net"
	"net/netip"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent"
)

// TestAdressesDeSansTunnels : la page web locale n'écoute ni sur la boucle
// locale ni sur un tunnel (relais0, wg* d'administration, tun*, tap*) ;
// wlan0 n'est servie que comme Wi‑Fi de gestion.
func TestAdressesDeSansTunnels(t *testing.T) {
	adresse := func(s string) []net.Addr {
		p := netip.MustParsePrefix(s)
		return []net.Addr{&net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), 32)}}
	}
	ifs := []agent.Interface{
		{Nom: "lo", Flags: net.FlagUp | net.FlagLoopback, Adresses: adresse("127.0.0.1/8")},
		{Nom: "eth0", Flags: net.FlagUp, Adresses: adresse("192.0.2.3/24")},
		{Nom: "wlan0", Flags: net.FlagUp, Adresses: adresse("10.42.0.1/24")},
		{Nom: "relais0", Flags: net.FlagUp, Adresses: adresse("10.99.0.1/32")},
		{Nom: "wg0", Flags: net.FlagUp, Adresses: adresse("10.99.1.1/32")},
		{Nom: "tun0", Flags: net.FlagUp, Adresses: adresse("10.99.2.1/32")},
	}
	if got := filtrerAdresses(ifs, interfaceWifi, false); !slices.Equal(got, []netip.Addr{netip.MustParseAddr("192.0.2.3")}) {
		t.Fatalf("réseau client %v", got)
	}
	if got := filtrerAdresses(ifs, interfaceWifi, true); !slices.Equal(got, []netip.Addr{netip.MustParseAddr("10.42.0.1")}) {
		t.Fatalf("Wi‑Fi de gestion %v", got)
	}
}
