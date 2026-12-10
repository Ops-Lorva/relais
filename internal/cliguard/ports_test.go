package cliguard

import (
	"slices"
	"testing"
)

// TestPortListForms: ArubaOS-Switch and Comware lines that name ports
// without entering an interface (the auditor's cases).
func TestPortListForms(t *testing.T) {
	for _, c := range []struct {
		iface string
		cmds  []string
		want  bool
	}{
		{"5", []string{"vlan 10 untagged 5"}, true},
		{"5", []string{"vlan 10 untagged 1-8"}, true},
		{"5", []string{"vlan 10 untagged 6-8"}, false},
		{"5", []string{"vlan 10 tagged 1-4,5"}, true},
		{"5", []string{"vlan 10 forbid 5"}, true},
		{"5", []string{"no vlan 10 untagged 5"}, true},
		{"5", []string{"vlan 10 no untagged 5"}, true},
		{"5", []string{"vlan 10 name users"}, false},
		{"5", []string{"spanning-tree 5 bpdu-filter"}, true},
		{"5", []string{"spanning-tree 1-10 admin-edge-port"}, true},
		{"5", []string{"spanning-tree 6 bpdu-filter"}, false},
		{"5", []string{"spanning-tree priority 4"}, false},
		{"5", []string{"spanning-tree vlan 1-4094"}, false},
		{"5", []string{"aaa port-access authenticator 5"}, true},
		{"5", []string{"aaa port-access mac-based 1-10"}, true},
		{"5", []string{"aaa port-access authenticator 6"}, false},
		{"5", []string{"no power-over-ethernet 5"}, true},
		{"5", []string{"power-over-ethernet 1-8 priority high"}, true},
		{"5", []string{"lldp admin-status 5 disabled"}, true},
		{"5", []string{"lldp admin-status 6 disabled"}, false},
		{"5", []string{"port-security 5 learn-mode static"}, true},
		{"5", []string{"trunk 4-6 trk1 lacp"}, true},
		{"5", []string{"interface 5 disable"}, true},
		{"GigabitEthernet1/0/5", []string{"port gigabitethernet 1/0/1 to gigabitethernet 1/0/20"}, true},
		{"GigabitEthernet1/0/5", []string{"port gigabitethernet 1/0/6 to gigabitethernet 1/0/20"}, false},
		{"GigabitEthernet1/0/5", []string{"port GE1/0/5"}, true},
		{"GigabitEthernet1/0/5", []string{"undo port GE1/0/5"}, true},
		{"GigabitEthernet1/0/5", []string{"group-member GE1/0/1 to GE1/0/8"}, true},
		{"GigabitEthernet1/0/5", []string{"port-group manual uplinks"}, true},
		{"GigabitEthernet1/0/5", []string{"port link-type trunk"}, false},
	} {
		if got := TouchesInterface(c.cmds, c.iface); got != c.want {
			t.Errorf("TouchesInterface(%q, %q) = %v, want %v", c.cmds, c.iface, got, c.want)
		}
		if c.want && !EntersInterface(c.cmds) {
			t.Errorf("EntersInterface(%q) = false", c.cmds)
		}
	}
	for _, cmds := range [][]string{
		{"vlan 10 untagged 6-8"}, {"spanning-tree 6 bpdu-filter"}, {"lldp admin-status 6 disabled"},
		{"aaa port-access authenticator 6"}, {"port gigabitethernet 1/0/6 to gigabitethernet 1/0/20"},
		{"port link-type trunk"},
	} {
		if !EntersInterface(cmds) {
			t.Errorf("EntersInterface(%q) = false", cmds)
		}
	}
	for _, cmds := range [][]string{{"vlan 10 name users"}, {"spanning-tree priority 4"}, {"spanning-tree mode mst"}} {
		if EntersInterface(cmds) {
			t.Errorf("EntersInterface(%q) = true", cmds)
		}
	}
}

// TestBoxPortLines: the lines of a batch that may change the box's
// port. Neighbour known: the lines naming it. Unknown: any line naming
// a port, and removing or shutting a VLAN (the hub does not know the
// box's VLAN).
func TestBoxPortLines(t *testing.T) {
	for _, c := range []struct {
		cmds  []string
		ports []string
		known bool
		want  []int // 1-based lines
	}{
		{[]string{"conf t", "interface gi1/0/5", "shutdown"}, []string{"Gi1/0/5"}, true, []int{2}},
		{[]string{"conf t", "interface gi1/0/6", "shutdown"}, []string{"Gi1/0/5"}, true, nil},
		{[]string{"config", "vlan 10", "untagged 5"}, []string{"5"}, true, []int{3}},
		{[]string{"config", "vlan 10 untagged 1-8"}, []string{"5"}, true, []int{2}},
		// Known neighbour: removing a VLAN is not seen (documented limit).
		{[]string{"config", "no vlan 10"}, []string{"5"}, true, nil},

		{[]string{"conf t", "interface gi1/0/6", "shutdown"}, nil, false, []int{2}},
		{[]string{"config", "vlan 10 untagged 6-8"}, nil, false, []int{2}},
		{[]string{"config", "no vlan 10"}, nil, false, []int{2}},
		{[]string{"system-view", "undo vlan 10"}, nil, false, []int{2}},
		{[]string{"config", "vlan 10", "shutdown"}, nil, false, []int{3}},
		{[]string{"config", "vlan 10", "disable"}, nil, false, []int{3}},
		{[]string{"config", "vlan 10", "no vlan 10"}, nil, false, []int{3}},
		{[]string{"conf t", "interface vlan 1", "shutdown"}, nil, false, []int{2, 3}},
		{[]string{"system-view", "interface vlan-interface 1", "shutdown"}, nil, false, []int{2, 3}},
		{[]string{"config", "vlan 10", "name users", "exit", "hostname x"}, nil, false, nil},
		{[]string{"config", "vlan 10", "exit", "router ospf 1", "shutdown"}, nil, false, nil},
		{[]string{"system-view", "port-group manual g", "shutdown"}, nil, false, []int{2}},
	} {
		got := BoxPortLines(c.cmds, c.ports, c.known)
		var lines []int
		for i, b := range got {
			if b {
				lines = append(lines, i+1)
			}
		}
		if len(got) != len(c.cmds) || !slices.Equal(lines, c.want) {
			t.Errorf("BoxPortLines(%q, %q, %v) = lines %v, want %v", c.cmds, c.ports, c.known, lines, c.want)
		}
	}
}
