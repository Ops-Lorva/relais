package cliguard

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// TouchesInterface reports whether a batch may change the interface
// named iface: the switch port the box is plugged into, whose change
// is always approved by a human. Names are compared across the usual
// abbreviations (gi1/0/5, Gi1/0/5, GigabitEthernet1/0/5, GE1/0/5 on
// Comware, 5 or 1/1/5 on Aruba) and inside ranges (interface range
// gi1/0/1 - 10, interface 1-10, untagged 1-8,12).
//
// It also reads the ArubaOS-Switch and Comware lines that name ports
// without entering an interface: vlan N untagged|tagged|forbid LIST,
// spanning-tree LIST …, aaa port-access … LIST, power-over-ethernet
// LIST, lldp admin-status LIST, port-security LIST, trunk LIST, port
// GE1/0/1 to GE1/0/8, group-member ….
//
// Conservative: an unreadable iface, or an interface line whose list
// cannot be read (interface range macro X, port-group), counts as
// touching it. It does not see a change that never names the port
// (removing the VLAN it carries, a global spanning-tree change).
func TouchesInterface(cmds []string, iface string) bool {
	if len(cmds) == 0 {
		return false
	}
	target, ok := parseRef(strings.ToLower(strings.Join(strings.Fields(iface), "")))
	if !ok {
		return true
	}
	return scanInterfaces(cmds, func(args []string) bool { return listTouches(args, target) },
		func(r portRange) bool { return r.contains(target) }, false)
}

// EntersInterface reports whether a batch may change any interface: it
// enters an interface's configuration (interface, interface range,
// port-group, in any form), changes a VLAN's or a trunk's port list,
// carries a port list or range (the ArubaOS-Switch and Comware forms of
// TouchesInterface), configures the current port (Comware port link-…),
// or names an interface elsewhere. The hub uses it when it cannot tell
// which port of the device faces the box: such a batch is then always
// approved by a human.
func EntersInterface(cmds []string) bool {
	return scanInterfaces(cmds, func([]string) bool { return true }, func(portRange) bool { return true }, true)
}

// BoxPortLines returns, for each line of cmds, whether it may change the
// switch port the box is plugged into. known: the box's neighbour at the
// device's address names that port (ports); a line touches one of them
// (TouchesInterface). Unknown: any line EntersInterface sees, and, as
// the hub does not know the box's VLAN, removing a VLAN (no vlan, undo
// vlan) or shutting one down inside a VLAN or VLAN interface context.
// With a known neighbour, removing or shutting the box's VLAN is not
// seen.
func BoxPortLines(cmds []string, ports []string, known bool) []bool {
	l := make([]bool, len(cmds))
	inVLAN := false
	for i, c := range cmds {
		one := []string{c}
		words := strings.Fields(strings.ToLower(c))
		if known {
			l[i] = slices.ContainsFunc(ports, func(p string) bool { return TouchesInterface(one, p) })
		} else {
			l[i] = EntersInterface(one) || removesVLAN(words) || inVLAN && shutsDown(words)
		}
		inVLAN = vlanContext(words, inVLAN)
	}
	return l
}

// removesVLAN: no vlan …, undo vlan ….
func removesVLAN(words []string) bool {
	return len(words) > 1 && (words[0] == "no" || words[0] == "undo") && abbrev(words[1], "vlan", 2)
}

// shutsDown: shutdown or disable, not negated.
func shutsDown(words []string) bool {
	return len(words) > 0 && (abbrev(words[0], "shutdown", 4) || abbrev(words[0], "disable", 4))
}

// contextWords enter a configuration context other than a VLAN's.
var contextWords = []string{"router", "line", "user-interface", "local-user", "policy-map", "class-map", "route-map",
	"ospf", "bgp", "rip", "isis", "port-group", "acl"}

// vlanContext: whether the batch is in a VLAN's or a VLAN interface's
// context after words, given in before it.
func vlanContext(words []string, in bool) bool {
	if len(words) == 0 {
		return in
	}
	switch w := words[0]; {
	case w == "vlan":
		return len(words) == 2 || in
	case abbrev(w, "interface", 3):
		return len(words) > 1 && strings.HasPrefix(words[1], "vl")
	case slices.Contains([]string{"exit", "quit", "end", "return"}, w), slices.Contains(contextWords, w):
		return false
	}
	return in
}

// scanInterfaces reports whether a line of cmds holds an interface list
// (after interface, tagged…) for which list is true, or elsewhere an
// interface name (typed, or a slot path) for which named is true; any:
// a line that configures the current port (port link-type) counts. Each
// part of a chained line and each quoted string (EEM action cli command
// "interface gi1/0/5") is read as a line; "interface" after another word
// starts a list too.
func scanInterfaces(cmds []string, list func(args []string) bool, named func(portRange) bool, any bool) bool {
	for _, c := range cmds {
		for _, seg := range segments(strings.ToLower(c)) {
			if scanSegment(strings.Fields(strings.ReplaceAll(seg, `"`, " ")), list, named, any) {
				return true
			}
		}
	}
	return false
}

// portToken: w starts a port list (5, 1-10, a1, trk1, 1/1/5,
// gi1/0/5…), not a VLAN's.
func portToken(w string) bool {
	piece, _, _ := strings.Cut(w, ",")
	r, ok := parseRange(piece)
	if !ok {
		return false
	}
	return r.typ == "" || knownType(r.typ) && !slices.Contains(expandType(r.typ), "vlan")
}

// portListAt returns the words from the first port list among
// words[from:], nil if none.
func portListAt(words []string, from int) []string {
	for i := from; i < len(words); i++ {
		if portToken(words[i]) {
			return words[i:]
		}
	}
	return nil
}

func scanSegment(words []string, list func(args []string) bool, named func(portRange) bool, any bool) bool {
	for len(words) > 0 && slices.Contains([]string{"no", "default", "undo", "do"}, words[0]) {
		words = words[1:]
	}
	if len(words) == 0 {
		return false
	}
	switch {
	case abbrev(words[0], "interface", 3):
		args := words[1:]
		if len(args) > 0 && abbrev(args[0], "range", 2) {
			args = args[1:]
		}
		if list(args) {
			return true
		}
	case abbrev(words[0], "tagged", 3) || abbrev(words[0], "untagged", 3) ||
		abbrev(words[0], "forbid", 3) || abbrev(words[0], "trunk", 3) || abbrev(words[0], "group-member", 6):
		if list(words[1:]) {
			return true
		}
	// ArubaOS-Switch: vlan N [no] untagged|tagged|forbid LIST.
	case words[0] == "vlan" && len(words) > 3 && vlanMembers(words[2:]) != nil:
		if list(vlanMembers(words[2:])) {
			return true
		}
	// spanning-tree LIST …, power-over-ethernet LIST, port-security LIST.
	case (abbrev(words[0], "spanning-tree", 5) || abbrev(words[0], "power-over-ethernet", 7) ||
		abbrev(words[0], "port-security", 6)) && len(words) > 1 && portToken(words[1]):
		if list(words[1:]) {
			return true
		}
	case words[0] == "aaa" && len(words) > 2 && abbrev(words[1], "port-access", 6) && portListAt(words, 2) != nil:
		if list(portListAt(words, 2)) {
			return true
		}
	case words[0] == "lldp" && len(words) > 2 && abbrev(words[1], "admin-status", 5) && portToken(words[2]):
		if list(words[2:]) {
			return true
		}
	// Comware: a port-group's members are not in the line.
	case abbrev(words[0], "port-group", 6):
		if list(nil) {
			return true
		}
	// Comware: port GE1/0/1 to GE1/0/8 (VLAN view), port link-type …
	// (the current interface's).
	case words[0] == "port":
		if len(words) > 1 && (portToken(words[1]) || knownType(strings.ReplaceAll(words[1], "-", ""))) {
			if list(words[1:]) {
				return true
			}
		} else if any {
			return true
		}
	default:
		for i, w := range words[1:] {
			if abbrev(w, "interface", 3) && scanSegment(words[i+1:], list, named, any) {
				return true
			}
			// Elsewhere, only a typed name (Gi1/0/5) or a slot path (1/1/5):
			// a bare number may be anything.
			for _, piece := range strings.Split(w, ",") {
				r, ok := parseRange(piece)
				if ok && (knownType(r.typ) || strings.Contains(piece, "/")) && named(r) {
					return true
				}
			}
		}
	}
	return false
}

var (
	listTo    = regexp.MustCompile(`\s+to\s+`)
	listComma = regexp.MustCompile(`\s*,\s*`)
	listDash  = regexp.MustCompile(`(\d)\s*-\s*`)
	listMerge = regexp.MustCompile(`(^|[\s,-])([a-z][a-z-]*)\s+(\d)`)
)

// vlanMembers returns the port list of "[no] untagged|tagged|forbid
// LIST", nil if words are not that.
func vlanMembers(words []string) []string {
	if len(words) > 0 && words[0] == "no" {
		words = words[1:]
	}
	if len(words) > 1 && (abbrev(words[0], "tagged", 3) || abbrev(words[0], "untagged", 3) || abbrev(words[0], "forbid", 3)) {
		return words[1:]
	}
	return nil
}

// listTouches reads the interface list that starts args; true if one of
// its ranges holds target, or if nothing in it can be read.
func listTouches(args []string, target ref) bool {
	s := strings.Join(args, " ")
	s = listTo.ReplaceAllString(s, "-")
	s = listComma.ReplaceAllString(s, ",")
	s = listDash.ReplaceAllString(s, "${1}-")
	s = listMerge.ReplaceAllString(s, "${1}${2}${3}") // "vlan 10", "GigabitEthernet 1/0/5"
	read := 0
	for _, item := range strings.Fields(s) {
		var ranges []portRange
		for _, piece := range strings.Split(item, ",") {
			r, ok := parseRange(piece)
			if !ok {
				ranges = nil
				break
			}
			ranges = append(ranges, r)
		}
		if ranges == nil {
			break
		}
		read++
		for _, r := range ranges {
			if r.contains(target) {
				return true
			}
		}
	}
	return read == 0
}

// ref is an interface name: its type, lowercased without dashes ("" on
// an Aruba port number), and its numbers. A subinterface (.10, :1)
// counts as its port.
type ref struct {
	typ  string
	path []int
}

var refPattern = regexp.MustCompile(`^([a-z][a-z-]*)?(\d+(?:/\d+)*)(?:[.:]\d+)?$`)

func parseRef(s string) (ref, bool) {
	m := refPattern.FindStringSubmatch(s)
	if m == nil {
		return ref{}, false
	}
	r := ref{typ: strings.ReplaceAll(m[1], "-", "")}
	for _, n := range strings.Split(m[2], "/") {
		v, err := strconv.Atoi(n)
		if err != nil {
			return ref{}, false
		}
		r.path = append(r.path, v)
	}
	return r, true
}

type portRange struct {
	typ        string
	start, end []int
}

// parseRange reads "gi1/0/1", "gi1/0/1-10", "1/1-1/10", "a1-a8",
// "gigabitethernet1/0/1-gigabitethernet1/0/8". A dash is a range only
// after a digit (Ten-GigabitEthernet keeps its own).
func parseRange(s string) (portRange, bool) {
	cut := -1
	for i := 1; i < len(s); i++ {
		if s[i] == '-' && s[i-1] >= '0' && s[i-1] <= '9' {
			cut = i
			break
		}
	}
	if cut < 0 {
		r, ok := parseRef(s)
		return portRange{r.typ, r.path, r.path}, ok
	}
	start, ok := parseRef(s[:cut])
	if !ok {
		return portRange{}, false
	}
	end, ok := parseRef(s[cut+1:])
	if !ok {
		return portRange{}, false
	}
	switch len(end.path) {
	case len(start.path):
	case 1:
		p := slices.Clone(start.path)
		p[len(p)-1] = end.path[0]
		end.path = p
	default:
		return portRange{}, false
	}
	return portRange{start.typ, start.path, end.path}, true
}

func (r portRange) contains(t ref) bool {
	return typeMatch(r.typ, t.typ) && len(r.start) == len(t.path) &&
		slices.Compare(r.start, t.path) <= 0 && slices.Compare(t.path, r.end) <= 0
}

// Interface type names, lowercased without dashes, and the short forms
// that are not their prefix.
var (
	typeNames = []string{
		"gigabitethernet", "fastethernet", "tengigabitethernet", "twogigabitethernet", "fivegigabitethernet",
		"twentyfivegige", "twentyfivegigabitethernet", "fortygigabitethernet", "fortygige", "hundredgige",
		"hundredgigabitethernet", "ethernet", "portchannel", "vlan", "vlaninterface", "bridgeaggregation",
		"routeaggregation", "loopback", "tunnel", "mgmt", "management", "appgigabitethernet", "mgigabitethernet",
		"lag", "trk",
	}
	typeAliases = map[string][]string{
		"ge": {"gigabitethernet"}, "xge": {"tengigabitethernet"}, "mge": {"mgigabitethernet"},
		"fge": {"fortygigabitethernet", "fortygige"}, "hge": {"hundredgigabitethernet", "hundredgige"},
		"wge": {"twentyfivegigabitethernet", "twentyfivegige"}, "tengige": {"tengigabitethernet"},
		"bagg": {"bridgeaggregation"}, "ragg": {"routeaggregation"}, "po": {"portchannel"},
		"vlanif": {"vlaninterface"}, "eth": {"ethernet"},
	}
)

func expandType(t string) []string {
	l := append([]string{t}, typeAliases[t]...)
	for _, n := range typeNames {
		if strings.HasPrefix(n, t) {
			l = append(l, n)
		}
	}
	return l
}

func knownType(t string) bool {
	return t != "" && len(expandType(t)) > 1
}

// typeMatch: a type may name the other one; a bare number (Aruba) may
// be any.
func typeMatch(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	eb := expandType(b)
	for _, x := range expandType(a) {
		if slices.Contains(eb, x) {
			return true
		}
	}
	return false
}
