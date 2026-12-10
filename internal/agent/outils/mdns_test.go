package outils

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// reponseMDNS builds a camera's response: its host name and two
// services, one of which carries the model.
func reponseMDNS(t *testing.T) []byte {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true, Authoritative: true})
	b.EnableCompression()
	if err := b.StartAnswers(); err != nil {
		t.Fatal(err)
	}
	ptr := func(nom, cible string) {
		h := dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(nom), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET, TTL: 120}
		if err := b.PTRResource(h, dnsmessage.PTRResource{PTR: dnsmessage.MustNewName(cible)}); err != nil {
			t.Fatal(err)
		}
	}
	ptr("1.0.0.127.in-addr.arpa.", "cam-0001.local.")
	ptr("_http._tcp.local.", "Page web._http._tcp.local.")
	ptr("_axis-video._tcp.local.", "ACME M100 - 00005E005301._axis-video._tcp.local.")
	p, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLireMDNS(t *testing.T) {
	var id identiteMDNS
	lireMDNS(reponseMDNS(t), &id)
	if id.Nom != "cam-0001" || id.Description != "ACME M100 - 00005E005301" {
		t.Fatalf("%+v", id)
	}
	// An unreadable packet changes nothing.
	lireMDNS([]byte{1, 2, 3}, &id)
	if id.Nom != "cam-0001" {
		t.Fatal("identité abîmée")
	}
	if q, err := questionMDNS(netip.MustParseAddr("192.0.2.44")); err != nil || len(q) == 0 || len(q) > 1400 {
		t.Fatalf("question : %d octets, %v", len(q), err)
	}
}

// TestIdentifierMDNS: a host that answers is identified, another one not
// queried is ignored.
func TestIdentifierMDNS(t *testing.T) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skip(err)
	}
	defer c.Close()
	ancien := portMDNS
	portMDNS = uint16(c.LocalAddr().(*net.UDPAddr).Port)
	defer func() { portMDNS = ancien }()
	rep := reponseMDNS(t)
	go func() {
		tampon := make([]byte, 2000)
		for {
			n, de, err := c.ReadFromUDPAddrPort(tampon)
			if err != nil {
				return
			}
			var p dnsmessage.Parser
			if _, err := p.Start(tampon[:n]); err != nil {
				continue
			}
			if q, err := p.AllQuestions(); err != nil || len(q) != len(servicesMDNS)+1 {
				continue
			}
			c.WriteToUDPAddrPort(rep, de)
		}
	}()
	ids := identifierMDNS(context.Background(), []netip.Addr{netip.MustParseAddr("127.0.0.1")})
	if id := ids[netip.MustParseAddr("127.0.0.1")]; id.Nom != "cam-0001" || id.Description != "ACME M100 - 00005E005301" {
		t.Fatalf("%+v", ids)
	}
}

func TestCompleterMDNS(t *testing.T) {
	o, _, _ := essai(t)
	var demandes []netip.Addr
	o.mdns = func(_ context.Context, l []netip.Addr) map[netip.Addr]identiteMDNS {
		demandes = l
		return map[netip.Addr]identiteMDNS{netip.MustParseAddr("192.0.2.10"): {Nom: "cam-0001", Description: "ACME M100"}, netip.MustParseAddr("192.0.2.11"): {Nom: "autre"}}
	}
	hotes := []Hote{{IP: "192.0.2.10", MAC: "00:00:5E:00:53:01"}, {IP: "192.0.2.11", MAC: "00:00:5E:00:53:02", Nom: "nvr.exemple"}, {IP: "192.0.2.12"}}
	o.completerMDNS(context.Background(), hotes)
	if len(demandes) != 2 || hotes[0].Nom != "cam-0001" || hotes[0].Description != "ACME M100" || hotes[1].Nom != "nvr.exemple" || hotes[2].Nom != "" {
		t.Fatalf("%v %+v", demandes, hotes)
	}
}
