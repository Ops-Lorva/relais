package outils

import (
	"context"
	"net"
	"net/netip"
	"testing"
)

func TestLireONVIF(t *testing.T) {
	var id identiteMDNS
	lireONVIF([]byte(`<d:ProbeMatch><d:Scopes>onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/hardware/M100-LV onvif://www.onvif.org/name/ACME%20M100-LV onvif://www.onvif.org/location/</d:Scopes></d:ProbeMatch>`), &id)
	if id.Description != "ACME M100-LV" || id.Genre != genreCamera {
		t.Fatalf("%+v", id)
	}
	id = identiteMDNS{}
	lireONVIF([]byte(`rien`), &id)
	if id != (identiteMDNS{}) {
		t.Fatalf("%+v", id)
	}
}

func TestLireSADP(t *testing.T) {
	var id identiteMDNS
	lireSADP([]byte(`<?xml version="1.0"?><ProbeMatch><Types>inquiry</Types><DeviceType>1</DeviceType><DeviceDescription>CAM-2143-I</DeviceDescription><DeviceSN>X</DeviceSN></ProbeMatch>`), &id)
	if id.Description != "CAM-2143-I" || id.Genre != genreCamera {
		t.Fatalf("%+v", id)
	}
}

// reponseSNMP builds a switch's response to paquetSNMP.
func reponseSNMP(descr, nom string) []byte {
	lien := func(oid []byte, v string) []byte {
		c := append(append([]byte{}, oid...), 0x04)
		if len(v) < 128 {
			c = append(c, byte(len(v)))
		} else {
			c = append(c, 0x82, byte(len(v)>>8), byte(len(v)))
		}
		return append(c, v...)
	}
	corps := append(lien(oidSysDescr, descr), lien(oidSysName, nom)...)
	return append([]byte{0x30, 0x82, 0x00, 0x00, 0x02, 0x01, 0x01}, corps...)
}

func TestLireSNMP(t *testing.T) {
	var id identiteMDNS
	long := "Switch de test, version 1.2\r\nCopyright " + string(make([]byte, 200))
	lireSNMP(reponseSNMP(long, "SW-ETAGE-3"), &id)
	if id.Nom != "SW-ETAGE-3" || id.Description != "Switch de test, version 1.2" || id.Genre != genreReseau {
		t.Fatalf("%+v", id)
	}
	if p := paquetSNMP(); len(p) != 57 || p[1] != 0x37 {
		t.Fatalf("paquet de %d octets", len(p))
	}
	// Truncated response: nothing is read, nothing breaks.
	id = identiteMDNS{}
	lireSNMP(reponseSNMP(long, "X")[:30], &id)
	if id != (identiteMDNS{}) {
		t.Fatalf("%+v", id)
	}
}

// TestSonder: the question goes to the host, its response is read.
func TestSonder(t *testing.T) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skip(err)
	}
	defer c.Close()
	go func() {
		tampon := make([]byte, 4000)
		for {
			_, de, err := c.ReadFromUDPAddrPort(tampon)
			if err != nil {
				return
			}
			c.WriteToUDPAddrPort(reponseSNMP("Routeur de test", "R1"), de)
		}
	}()
	s := sondes()[2]
	s.port = uint16(c.LocalAddr().(*net.UDPAddr).Port)
	s.attente = s.attente / 4
	r := map[netip.Addr]identiteMDNS{}
	sonder(context.Background(), s, []netip.Addr{netip.MustParseAddr("127.0.0.1")}, r)
	if id := r[netip.MustParseAddr("127.0.0.1")]; id.Nom != "R1" || id.Description != "Routeur de test" {
		t.Fatalf("%+v", r)
	}
}
