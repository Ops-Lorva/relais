package cliguard

import "strings"

// netWords: the command words the guard knows on the network platforms
// (exec, configuration and their sub-modes, all platforms together). A
// word a line starts with that is none of them, nor an abbreviation of
// one from 2 characters on, may be a word an earlier line defined (an
// alias in a syntax the guard does not model): see Classify. An alias
// named after an abbreviation of a known word is not seen.
var netWords = []string{
	// Exec.
	"show", "display", "ping", "traceroute", "tracert", "dir", "cd", "pwd", "more", "copy", "write", "save",
	"configure", "config", "system-view", "end", "exit", "quit", "return", "enable", "disable", "terminal",
	"screen-length", "clear", "reset", "debug", "undebug", "test", "send", "login", "logout", "ssh", "telnet",
	"clock", "verify", "mkdir", "cli", "checkpoint", "do",
	// Global configuration.
	"hostname", "sysname", "interface", "vlan", "no", "default", "undo", "ip", "ipv6", "router", "line",
	"user-interface", "username", "local-user", "user", "user-group", "user-role", "role", "password", "service",
	"logging", "info-center", "ntp", "ntp-service", "sntp", "timesync", "time", "banner", "header", "aaa",
	"radius-server", "radius", "tacacs-server", "tacacs", "hwtacacs", "domain", "access-list", "acl", "rule",
	"cdp", "lldp", "crypto", "key", "keychain", "key-string", "mac", "mac-address", "mac-address-table", "mls",
	"qos", "policy-map", "class-map", "class", "police", "service-policy", "route-map", "match", "set", "vrf",
	"feature", "track", "monitor", "mirror", "mirror-port", "mirroring-group", "port", "port-group",
	"port-security", "port-access", "port-isolate", "trunk", "lacp", "link-aggregation", "lag", "power", "poe",
	"power-over-ethernet", "storm-control", "errdisable", "udld", "vtp", "dot1x", "authentication", "mab",
	"archive", "file", "http", "https-server", "web-management", "rest-interface", "console", "dhcp",
	"dhcp-snooping", "dhcp-relay", "arp", "arp-protect", "dns", "ip-domain", "nameserver", "snmp-server",
	"snmp-agent", "snmpv3", "snmp", "spanning-tree", "stp", "loop-protect", "loopback-detection", "sflow", "igmp",
	"multicast", "routing", "vsx", "vsf", "vpc", "fex", "mclag", "stack", "irf", "management-vlan",
	"primary-vlan", "max-vlans", "include-credentials", "telnet-server", "oobm", "jumbo", "voice", "super",
	"bpdu-protection", "apply", "rate-limit", "fault-finder", "ip-helper", "errdisable", "location", "contact",
	"system", "hardware", "license", "boot", "event", "alias", "macro",
	// Interface, VLAN, line and routing sub-modes.
	"name", "description", "shutdown", "switchport", "speed", "duplex", "mtu", "channel-group", "encapsulation",
	"bandwidth", "delay", "standby", "hsrp", "vrrp", "glbp", "network", "neighbor", "address-family",
	"redistribute", "passive-interface", "router-id", "area", "maximum-paths", "distance", "default-information",
	"summary-address", "ospf", "bgp", "rip", "isis", "peer", "import-route", "untagged", "tagged", "forbid",
	"load-interval", "negotiation", "media-type", "keepalive", "carrier-delay", "bfd", "tunnel", "source",
	"destination", "transport", "exec-timeout", "privilege", "access-class", "history", "length", "width",
	"session-timeout", "idle-timeout", "authentication-mode", "authorization-attribute", "service-type",
	"protocol", "jumboframe", "flow-control", "flowcontrol", "broadcast-suppression", "combo", "group-member",
	"permit", "deny", "remark", "sequence", "vlan-interface", "nat", "standby", "ipv4", "address", "gateway",
	"secondary", "routing-instance", "remote-as", "update-source", "next-hop-self", "timers", "metric",
	"cost", "priority", "preempt", "instance", "region-name", "revision", "active", "mode", "member",
}

// netCommandWord returns the command word of a network line (after do),
// "" on Linux and an unknown platform.
func netCommandWord(p Platform, line string) string {
	if p == Linux || !known(p) {
		return ""
	}
	words := strings.Fields(strings.ToLower(line))
	for len(words) > 1 && words[0] == "do" {
		words = words[1:]
	}
	if len(words) == 0 {
		return ""
	}
	return words[0]
}

// knownNetWord: w is a known command word, spelled out or abbreviated
// from 2 characters on.
func knownNetWord(w string) bool {
	for _, v := range netWords {
		if w == v || abbrev(w, v, 2) {
			return true
		}
	}
	return false
}
