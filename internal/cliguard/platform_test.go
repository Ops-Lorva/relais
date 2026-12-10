package cliguard

import (
	"slices"
	"testing"
)

func TestDetectPlatform(t *testing.T) {
	for _, c := range []struct {
		brand, model, kind string
		want               Platform
	}{
		{"Cisco", "C9200L-24P-4G", "switch", IOS},
		{"cisco", "WS-C2960X-48FPD-L", "switch", IOS},
		{"Cisco", "ISR4331", "routeur", IOS},
		{"Cisco", "", "switch", IOS},
		{"Cisco", "N9K-C93180YC-EX", "switch", NXOS},
		{"Cisco", "Nexus 3048", "switch", NXOS},
		{"Cisco", "ASA5506-X", "pare-feu", Unknown},
		{"Cisco", "FPR-1010", "pare-feu", Unknown},
		{"Cisco", "MS120-8", "switch", Unknown},
		{"Cisco", "CBS350-24P", "switch", Unknown},
		{"Cisco", "AIR-AP2802I", "borne", Unknown},
		{"Aruba", "2930F-24G", "switch", ArubaOSSwitch},
		{"HPE", "Aruba 2530-48G", "switch", ArubaOSSwitch},
		{"HP", "ProCurve 2810-24G", "switch", ArubaOSSwitch},
		{"Hewlett Packard Enterprise", "5406R zl2", "switch", ArubaOSSwitch},
		{"Aruba", "6300M", "switch", AOSCX},
		{"Aruba", "CX 8325", "switch", AOSCX},
		{"Aruba", "6100 12G", "switch", AOSCX},
		{"H3C", "S5130S-28P-EI", "switch", Comware},
		{"HPE", "FlexFabric 5700", "switch", Comware},
		{"HPE", "FlexNetwork 5130 EI", "switch", Comware},
		{"Dell", "PowerEdge R740 Debian", "serveur", Linux},
		{"Raspberry Pi", "4 Model B", "serveur", Linux},
		{"Dell", "PowerEdge R740", "serveur", Unknown},
		{"Juniper", "EX2300", "switch", Unknown},
		{"MikroTik", "CRS326", "switch", Unknown},
		{"", "", "", Unknown},
		{"Aruba", "", "switch", Unknown},
		{"Aruba", "AP-515", "borne", Unknown},
	} {
		if got := DetectPlatform(c.brand, c.model, c.kind); got != c.want {
			t.Errorf("DetectPlatform(%q, %q, %q) = %q, want %q", c.brand, c.model, c.kind, got, c.want)
		}
	}
}

func TestPagerCommands(t *testing.T) {
	for p, want := range map[Platform][]string{
		IOS:           {"terminal length 0", "terminal width 0"},
		NXOS:          {"terminal length 0", "terminal width 511"},
		ArubaOSSwitch: {"no page"},
		AOSCX:         {"no page"},
		Comware:       {"screen-length disable"},
		Linux:         nil,
		Unknown:       nil,
	} {
		if got := PagerCommands(p); !slices.Equal(got, want) {
			t.Errorf("PagerCommands(%q) = %q, want %q", p, got, want)
		}
	}
	// The caller may not alter the package's lists.
	PagerCommands(IOS)[0] = "x"
	if PagerCommands(IOS)[0] != "terminal length 0" {
		t.Error("PagerCommands returns a shared slice")
	}
}
