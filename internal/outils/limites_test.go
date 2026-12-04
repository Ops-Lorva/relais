package outils

import (
	"slices"
	"testing"
	"time"

	agentoutils "github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Le hub ne propose que ce que le boîtier accepte : sans quoi une
// capture d'une heure ou 50 pings partent pour être refusés là-bas.
func TestLimitesAligneesSurLeBoitier(t *testing.T) {
	if want := []int{30, 60, 300, 900}; !slices.Equal(dureesCapture, want) {
		t.Errorf("durées = %v, attendu %v", dureesCapture, want)
	}
	for _, s := range dureesCapture {
		if time.Duration(s)*time.Second > agentoutils.DureeMaxCapture {
			t.Errorf("durée %d s au-delà de DureeMaxCapture (%v)", s, agentoutils.DureeMaxCapture)
		}
	}
	if want := []int{4, 10, 20}; !slices.Equal(nombresPing, want) {
		t.Errorf("pings = %v, attendu %v", nombresPing, want)
	}
	for _, n := range nombresPing {
		if n > agentoutils.PingMax {
			t.Errorf("ping %d au-delà de PingMax (%d)", n, agentoutils.PingMax)
		}
	}
}

// Le hub ne propose comme serveur DNS que ce que le boîtier accepte :
// les serveurs qu'il a remontés, jamais une adresse de son LAN.
func TestServeursDNSAlignesSurLeBoitier(t *testing.T) {
	r := agentproto.Reseau{Passerelle: "10.1.10.1", Adresses: []string{"10.1.10.20/24"},
		DNS: []string{"10.1.10.53", "127.0.0.53", "2001:db8::53", "pas une ip"}}
	proposes := serveursDNS(r)
	if want := []string{"10.1.10.53"}; !slices.Equal(proposes, want) {
		t.Errorf("proposés = %v, attendu %v", proposes, want)
	}
	for _, s := range proposes {
		if !agentoutils.ServeurDNSAdmis(r.DNS, s) {
			t.Errorf("%s proposé, refusé par le boîtier", s)
		}
	}
	for _, s := range []string{"10.1.10.1", "10.1.10.20"} {
		if agentoutils.ServeurDNSAdmis(r.DNS, s) || slices.Contains(proposes, s) {
			t.Errorf("%s : adresse du LAN tenue pour un DNS", s)
		}
	}
}
