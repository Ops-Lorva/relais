package outils

import (
	"slices"
	"testing"
	"time"

	agentoutils "github.com/Ops-Lorva/relais/internal/agent/outils"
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
