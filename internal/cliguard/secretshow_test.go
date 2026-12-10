package cliguard

import "testing"

// TestSecretShow: the read-only outputs that print secrets always need a
// person in the hub (secret_show, hard), on each platform's spelling.
func TestSecretShow(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX} {
		checkLines(t, p, []lineCase{
			{"show vtp password", Hard, ReasonSecretShow},
			{"sh vtp pass", Hard, ReasonSecretShow},
			{"show snmp", Hard, ReasonSecretShow},
			{"show snmp group", Hard, ReasonSecretShow},
			{"show snmp-server", Hard, ReasonSecretShow},
			{"show snmpv3 user", Hard, ReasonSecretShow},
			{"show radius", Hard, ReasonSecretShow},
			{"show radius-server", Hard, ReasonSecretShow},
			{"show tacacs", Hard, ReasonSecretShow},
			{"show tacacs-server", Hard, ReasonSecretShow},
			{"show aaa servers", Hard, ReasonSecretShow},
			{"show crypto key mypubkey rsa", Hard, ReasonSecretShow},
			{"show crypto isakmp key", Hard, ReasonSecretShow},
			{"show crypto ikev2 keyring", Hard, ReasonSecretShow},
			{"show crypto pre-shared-key", Hard, ReasonSecretShow},
			{"show wireless security", Hard, ReasonSecretShow},
			{"show wlan id 1", Hard, ReasonSecretShow},
			{"show key chain", Hard, ReasonSecretShow},
			{"show keychain", Hard, ReasonSecretShow},
			{"show standby", Hard, ReasonSecretShow},
			{"show standby brief", Hard, ReasonSecretShow},
			{"show vrrp", Hard, ReasonSecretShow},
			{"show glbp", Hard, ReasonSecretShow},
			{"show ip ospf interface", Hard, ReasonSecretShow},
			{"show ip ospf virtual-links", Hard, ReasonSecretShow},

			{"show vtp status", ReadOnly, ""},
			{"show ip ospf neighbor", ReadOnly, ""},
			{"show running-config", ReadOnly, ""},
			{"show spanning-tree", ReadOnly, ""},
			{"show version", ReadOnly, ""},
			{"show crypto ipsec sa", ReadOnly, ""},
		})
	}
	checkLines(t, Comware, []lineCase{
		{"display snmp-agent community", Hard, ReasonSecretShow},
		{"display snmp-agent", Hard, ReasonSecretShow},
		{"dis snmp", Hard, ReasonSecretShow},
		{"display radius scheme", Hard, ReasonSecretShow},
		{"display hwtacacs scheme", Hard, ReasonSecretShow},
		{"display vrrp verbose", Hard, ReasonSecretShow},
		{"display keychain", Hard, ReasonSecretShow},
		{"display ospf interface", Hard, ReasonSecretShow},
		{"display ike keychain", Hard, ReasonSecretShow},
		{"display interface brief", ReadOnly, ""},
		{"display ospf peer", ReadOnly, ""},
	})
}

// TestSecretSections: the sections of the configuration that hold
// secrets are secret_show; the whole configuration stays read-only (its
// output is scrubbed).
func TestSecretSections(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX} {
		for _, section := range []string{"aaa", "snmp", "snmp-server", "tacacs", "tacacs+", "radius", "hsrp", "standby",
			"vrrp", "key", "crypto", "wireless", "username", "line"} {
			checkLines(t, p, []lineCase{
				{"show running-config " + section, Hard, ReasonSecretShow},
				{"sh run " + section, Hard, ReasonSecretShow},
				{"show startup-config " + section, Hard, ReasonSecretShow},
			})
		}
		checkLines(t, p, []lineCase{
			{"show running-config", ReadOnly, ""},
			{"show running-config all", ReadOnly, ""},
			{"show run interface gi1/0/5", ReadOnly, ""},
			{"show running-config vlan", ReadOnly, ""},
		})
	}
	checkLines(t, Comware, []lineCase{
		{"display current-configuration configuration snmp-agent", Hard, ReasonSecretShow},
		{"display current-configuration configuration radius", Hard, ReasonSecretShow},
		{"dis cu conf local-user", Hard, ReasonSecretShow},
		{"display saved-configuration configuration hwtacacs", Hard, ReasonSecretShow},
		{"display current-configuration configuration line", Hard, ReasonSecretShow},
		{"display current-configuration", ReadOnly, ""},
		{"display current-configuration interface", ReadOnly, ""},
	})
}
