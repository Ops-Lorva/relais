package cliguard

import "testing"

func TestTouchesInterface(t *testing.T) {
	for _, c := range []struct {
		iface string
		cmds  []string
		want  bool
	}{
		// Cisco, full and abbreviated names on both sides.
		{"GigabitEthernet1/0/5", []string{"conf t", "interface gi1/0/5", "shutdown"}, true},
		{"gi1/0/5", []string{"conf t", "interface GigabitEthernet1/0/5", "shutdown"}, true},
		{"Gi1/0/5", []string{"conf t", "int g1/0/5", "shut"}, true},
		{"gi1/0/5", []string{"conf t", "interface gi1/0/6", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "interface gi1/0/50", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "interface te1/0/5", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "interface gi2/0/5", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "interface vlan 10", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "default interface gi1/0/5"}, true},
		{"gi1/0/5", []string{"conf t", "no interface gi1/0/5.10"}, true},
		{"gi1/0/5", []string{"conf t", "interface gi1/0/5.10", "encapsulation dot1q 10"}, true},
		// Ranges.
		{"gi1/0/5", []string{"conf t", "interface range gi1/0/1 - 10", "shutdown"}, true},
		{"gi1/0/5", []string{"conf t", "int ra gi1/0/1-10", "shutdown"}, true},
		{"gi1/0/5", []string{"conf t", "interface range gi1/0/1 - 4, gi1/0/6 - 10", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "interface range gi1/0/1 - 4 , gi1/0/5", "shutdown"}, true},
		{"gi1/0/5", []string{"conf t", "interface range gi1/0/1 - 4,gi1/0/5", "shutdown"}, true},
		{"gi1/0/5", []string{"conf t", "interface range gi2/0/1 - 48", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "interface range te1/0/1 - 8", "shutdown"}, false},
		{"gi1/0/5", []string{"conf t", "interface range macro UPLINKS", "shutdown"}, true},
		// Comware.
		{"GigabitEthernet1/0/5", []string{"system-view", "interface GE1/0/5", "shutdown"}, true},
		{"GE1/0/5", []string{"sys", "interface range GigabitEthernet1/0/1 to GigabitEthernet1/0/8", "shutdown"}, true},
		{"GE1/0/5", []string{"sys", "interface range GigabitEthernet1/0/6 to GigabitEthernet1/0/8", "shutdown"}, false},
		{"XGE1/0/49", []string{"sys", "interface Ten-GigabitEthernet1/0/49", "shutdown"}, true},
		// Aruba: numbers, members, ranges, VLAN membership, one-line forms.
		{"5", []string{"config", "interface 5", "disable"}, true},
		{"5", []string{"config", "interface 1-10", "disable"}, true},
		{"5", []string{"config", "interface 6-10", "disable"}, false},
		{"5", []string{"config", "interface 5 disable"}, true},
		{"5", []string{"config", "vlan 10", "untagged 1-8,12"}, true},
		{"5", []string{"config", "vlan 10", "no tagged 5"}, true},
		{"5", []string{"config", "vlan 10", "untagged 6-8"}, false},
		{"5", []string{"config", "vlan 5", "name five"}, false},
		{"5", []string{"config", "trunk 4-5 trk1 lacp"}, true},
		{"A5", []string{"config", "interface a1-a8", "disable"}, true},
		{"1/1/5", []string{"config", "interface 1/1/1-1/1/10", "shutdown"}, true},
		{"1/1/5", []string{"config", "interface 1/1/6-1/1/10", "shutdown"}, false},
		{"1/5", []string{"config", "interface 1/1-1/10", "disable"}, true},
		{"1/1/5", []string{"config", "vlan 10", "interface 1/1/5", "vlan access 10"}, true},
		// The name appearing in any other line counts too.
		{"gi1/0/5", []string{"conf t", "monitor session 1 source interface Gi1/0/5"}, true},
		{"gi1/0/5", []string{"conf t", "monitor session 1 source interface Gi1/0/6"}, false},
		{"5", []string{"config", "ntp authentication-key 1 md5 x"}, false},
		// An unreadable name of the box's port: always touched.
		{"", []string{"conf t", "hostname x"}, true},
		{"???", []string{"conf t", "hostname x"}, true},
		{"gi1/0/5", nil, false},
	} {
		if got := TouchesInterface(c.cmds, c.iface); got != c.want {
			t.Errorf("TouchesInterface(%q, %q) = %v, want %v", c.cmds, c.iface, got, c.want)
		}
	}
}

func TestEntersInterface(t *testing.T) {
	for _, c := range []struct {
		cmds []string
		want bool
	}{
		{[]string{"conf t", "interface gi1/0/5", "shutdown"}, true},
		{[]string{"conf t", "int ra gi1/0/1-10", "shut"}, true},
		{[]string{"conf t", "interface vlan 10", "ip address 10.0.0.1 255.255.255.0"}, true},
		{[]string{"conf t", "default interface gi1/0/5"}, true},
		{[]string{"conf t", "no interface Port-channel1"}, true},
		{[]string{"system-view", "interface GE1/0/5", "undo shutdown"}, true},
		{[]string{"config", "interface 5 disable"}, true},
		{[]string{"config", "vlan 10", "untagged 1-8"}, true},
		{[]string{"config", "vlan 10", "no tagged 5"}, true},
		{[]string{"config", "trunk 4-5 trk1 lacp"}, true},
		{[]string{"conf t", "monitor session 1 source interface Gi1/0/6"}, true},
		{[]string{"config", "vlan 10", "name users"}, false},
		{[]string{"conf t", "hostname sw-core", "end"}, false},
		{[]string{"conf t", "ntp server 10.0.0.1", "snmp-server location Lyon"}, false},
		{[]string{"write memory"}, false},
		{nil, false},
	} {
		if got := EntersInterface(c.cmds); got != c.want {
			t.Errorf("EntersInterface(%q) = %v, want %v", c.cmds, got, c.want)
		}
	}
}
