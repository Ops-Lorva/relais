package main

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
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

// executeurSansWifi : nmcli ne voit aucune interface.
type executeurSansWifi struct{}

func (executeurSansWifi) Lancer(ctx context.Context, nom string, args ...string) ([]byte, error) {
	return nil, nil
}

// TestWifiSansInterfaceJournaliseAuChangement : sans interface Wi‑Fi, la
// ligne « Wi‑Fi du hub : pas d'interface… » n'est écrite qu'au passage
// dans cet état, pas à chaque envoi de réglages.
func TestWifiSansInterfaceJournaliseAuChangement(t *testing.T) {
	dossier := bancService(t)
	if err := agentclient.EcrireEtat(filepath.Join(dossier, "agent.json"), agentclient.EtatLocal{Jeton: "j"}); err != nil {
		t.Fatal(err)
	}
	var journal bytes.Buffer
	log.SetOutput(&journal)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	b := &boitier{dossier: dossier, changements: make(chan struct{}, 1),
		wifi: agent.NouveauWifi(dossier, nm.Nmcli(executeurSansWifi{}))}
	r := agentproto.Reglages{Version: 3, WifiNom: "Relais-06", WifiMotDePasse: "motdepasse-06"}
	for range 3 {
		b.appliquerReglages(r)
	}
	if n := strings.Count(journal.String(), "Wi‑Fi du hub : pas d'interface"); n != 1 {
		t.Fatalf("%d ligne(s) :\n%s", n, journal.String())
	}
	// Hors de l'état (Wi‑Fi invalide), puis de nouveau sans interface : une
	// nouvelle ligne.
	b.appliquerReglages(agentproto.Reglages{Version: 4, WifiNom: "x"})
	b.appliquerReglages(r)
	if n := strings.Count(journal.String(), "Wi‑Fi du hub : pas d'interface"); n != 2 {
		t.Fatalf("%d ligne(s) :\n%s", n, journal.String())
	}
}
