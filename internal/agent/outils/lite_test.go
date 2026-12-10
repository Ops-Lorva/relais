package outils

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// liteTrial is essai with the lite tools, on a host that also carries
// Docker and libvirt interfaces.
func liteTrial(t *testing.T) (*lanceur, *fauxFlux) {
	t.Helper()
	o, _, f := essai(t)
	o.lite = true
	o.interfaces = func() ([]string, error) {
		return []string{"lo", "ens18", "docker0", "br-1a2b3c", "veth12ab", "virbr0"}, nil
	}
	return o, f
}

// TestNewLite: the lite tools are built in lite mode; Nouveau is not.
func TestNewLite(t *testing.T) {
	if o := NewLite(t.TempDir(), &fauxExec{}).(*lanceur); !o.lite {
		t.Fatal("NewLite not lite")
	}
	if o := Nouveau(t.TempDir(), &fauxExec{}).(*lanceur); o.lite {
		t.Fatal("Nouveau lite")
	}
}

// TestLiteCaptureRefusesVirtualInterfaces: in lite, a capture is refused
// on the host's container and VM interfaces before anything runs.
func TestLiteCaptureRefusesVirtualInterfaces(t *testing.T) {
	o, f := liteTrial(t)
	for _, name := range []string{"docker0", "br-1a2b3c", "veth12ab", "virbr0", "lo"} {
		if _, err := o.Capturer(context.Background(), Capture{Interface: name, Duree: time.Second}); !errors.Is(err, ErrInvalide) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.appels) != 0 {
		t.Fatalf("run: %v", f.appels)
	}
	id, err := o.Capturer(context.Background(), Capture{Interface: "ens18", Duree: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, o, id)
}

// TestLiteScanRate: in lite, nmap runs with a lower rate cap than on a
// box; the full tools keep theirs.
func TestLiteScanRate(t *testing.T) {
	o, f := liteTrial(t)
	id, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "192.0.2.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, o, id)
	args := strings.Join(f.dernier(), " ")
	if !strings.Contains(args, " --max-rate 100 ") || strings.Contains(args, "--max-rate 200") {
		t.Fatalf("%s", args)
	}
	full, _, ff := essai(t)
	id, err = full.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "192.0.2.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, full, id)
	if !strings.Contains(strings.Join(ff.dernier(), " "), " --max-rate 200 ") {
		t.Fatalf("%v", ff.dernier())
	}
}

// TestLiteOneScanAtATime: a second scan is refused while one runs.
func TestLiteOneScanAtATime(t *testing.T) {
	o, _ := liteTrial(t)
	o.scan = "scan-running"
	if _, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "192.0.2.0/24"}); !errors.Is(err, ErrOccupe) {
		t.Fatalf("%v", err)
	}
}

// TestLiteRoutes: in lite, the networks of the host's virtual interfaces
// are neither scannable nor reachable through the default route.
func TestLiteRoutes(t *testing.T) {
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"ens18\t0001A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n" +
		"ens18\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"virbr0\t007AA8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n"
	if got := routesNoyauFor(strings.NewReader(route), scannableLite); !slices.Equal(got, prefixes("192.168.1.0/24")) {
		t.Fatalf("lite routes %v", got)
	}
	defaut, forbidden := routesHorsScanFor(strings.NewReader(route), scannableLite)
	if !defaut || !slices.Equal(forbidden, prefixes("172.17.0.0/16", "192.168.122.0/24")) {
		t.Fatalf("lite default %v forbidden %v", defaut, forbidden)
	}
	// The full box keeps treating docker0 as its own (unchanged behaviour).
	if got := routesNoyau(strings.NewReader(route)); len(got) != 3 {
		t.Fatalf("full routes %v", got)
	}
	for name, want := range map[string]bool{"ens18": true, "docker0": false, "veth1": false, "lo": false, "relais0": false} {
		if scannableLite(name) != want {
			t.Errorf("scannableLite(%q) != %v", name, want)
		}
	}
}
