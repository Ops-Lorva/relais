// Package cliguard classifies the command lines an AI asks to run on a
// site's device through a box (MCP server, step 3): read-only, needing
// a human's approval, or hard (always approved by a human in the hub,
// even in Go mode). Anything it does not recognise is never read-only.
// It also suggests the CLI platform of a device from its record (a
// suggestion for the person who sets the platform of a connection: the
// record may be edited by an API key, so it never decides a class), the
// commands that turn its pager off, and whether a configuration batch
// touches a given interface. Pure: no I/O, no state.
package cliguard

import (
	"regexp"
	"strings"
)

// Platform is the command language of a device.
type Platform string

const (
	Unknown       Platform = "unknown"
	IOS           Platform = "ios" // IOS and IOS-XE
	NXOS          Platform = "nxos"
	ArubaOSSwitch Platform = "arubaos-switch" // ArubaOS-Switch, ProCurve
	AOSCX         Platform = "aos-cx"
	Comware       Platform = "comware"
	Linux         Platform = "linux"
)

var (
	// Cisco models whose CLI is not IOS: firewalls, cloud-managed and
	// small business switches, access points.
	ciscoNotIOS = regexp.MustCompile(`^(asa|fpr|firepower|ftd|meraki|m[srxgv]\d|sg\d|cbs\d|sf\d|rv\d|air-|cw9|c9\d{2}ax|ap\d)`)
	ciscoNXOS   = regexp.MustCompile(`^(n\d+k|nexus)`)
	// AOS-CX: the CX family and its numbered series.
	arubaCX = regexp.MustCompile(`(^|\s)(cx\b|4100i|6[0-4]\d\d|8[0-9]{3}|9300|10000)`)
	// ArubaOS-Switch: ProCurve and the 2xxx, 3xxx, 54xx series.
	arubaOSSwitch = regexp.MustCompile(`(^|\s)(procurve|2[0-9]{3}|3[0-9]{3}|54\d\d)`)
	// Comware, under the HPE brand.
	hpeComware = regexp.MustCompile(`flexfabric|flexnetwork|comware|(^|\s)(5130|5510|5710|5940|5945|5950|7500|12900)\b`)
	linuxNames = regexp.MustCompile(`linux|debian|ubuntu|raspberry|proxmox|centos|red hat|rhel|rocky|alma|fedora`)
)

// DetectPlatform deduces the platform from a device record's brand,
// model and type (docsite.Equipement: Marque, Modele, Type). Only a
// suggestion pre-selected in the hub's form: an API key may edit the
// record, so the executor never uses it; the platform is the declared
// connection's. A device it does not recognise for sure is Unknown.
func DetectPlatform(brand, model, kind string) Platform {
	b := strings.ToLower(strings.TrimSpace(brand))
	m := strings.ToLower(strings.TrimSpace(model))
	if linuxNames.MatchString(b) || linuxNames.MatchString(m) {
		return Linux
	}
	network := kind == "switch" || kind == "routeur"
	switch {
	case strings.HasPrefix(b, "cisco"):
		if ciscoNXOS.MatchString(m) {
			return NXOS
		}
		if ciscoNotIOS.MatchString(m) || !network {
			return Unknown
		}
		return IOS
	case strings.HasPrefix(b, "h3c"):
		if network {
			return Comware
		}
	case strings.HasPrefix(b, "aruba"), strings.HasPrefix(b, "hp"), strings.HasPrefix(b, "hewlett"):
		if !network {
			return Unknown
		}
		switch {
		case hpeComware.MatchString(m):
			return Comware
		case arubaCX.MatchString(m):
			return AOSCX
		case arubaOSSwitch.MatchString(m):
			return ArubaOSSwitch
		}
	}
	return Unknown
}
