package cliguard

import "testing"

// TestSecretShow: the read-only outputs that print secrets need approval
// (secret_show), on each platform's spelling.
func TestSecretShow(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX} {
		checkLines(t, p, []lineCase{
			{"show vtp password", Approval, ReasonSecretShow},
			{"sh vtp pass", Approval, ReasonSecretShow},
			{"show snmp", Approval, ReasonSecretShow},
			{"show snmp group", Approval, ReasonSecretShow},
			{"show snmp-server", Approval, ReasonSecretShow},
			{"show snmpv3 user", Approval, ReasonSecretShow},
			{"show radius", Approval, ReasonSecretShow},
			{"show radius-server", Approval, ReasonSecretShow},
			{"show tacacs", Approval, ReasonSecretShow},
			{"show tacacs-server", Approval, ReasonSecretShow},
			{"show aaa servers", Approval, ReasonSecretShow},
			{"show crypto key mypubkey rsa", Approval, ReasonSecretShow},
			{"show crypto isakmp key", Approval, ReasonSecretShow},
			{"show crypto ikev2 keyring", Approval, ReasonSecretShow},
			{"show crypto pre-shared-key", Approval, ReasonSecretShow},
			{"show wireless security", Approval, ReasonSecretShow},
			{"show wlan id 1", Approval, ReasonSecretShow},
			{"show key chain", Approval, ReasonSecretShow},
			{"show keychain", Approval, ReasonSecretShow},
			{"show standby", Approval, ReasonSecretShow},
			{"show standby brief", Approval, ReasonSecretShow},
			{"show vrrp", Approval, ReasonSecretShow},
			{"show glbp", Approval, ReasonSecretShow},
			{"show ip ospf interface", Approval, ReasonSecretShow},
			{"show ip ospf virtual-links", Approval, ReasonSecretShow},

			{"show vtp status", ReadOnly, ""},
			{"show ip ospf neighbor", ReadOnly, ""},
			{"show running-config", ReadOnly, ""},
			{"show spanning-tree", ReadOnly, ""},
			{"show version", ReadOnly, ""},
			{"show crypto ipsec sa", ReadOnly, ""},
		})
	}
	checkLines(t, Comware, []lineCase{
		{"display snmp-agent community", Approval, ReasonSecretShow},
		{"display snmp-agent", Approval, ReasonSecretShow},
		{"dis snmp", Approval, ReasonSecretShow},
		{"display radius scheme", Approval, ReasonSecretShow},
		{"display hwtacacs scheme", Approval, ReasonSecretShow},
		{"display vrrp verbose", Approval, ReasonSecretShow},
		{"display keychain", Approval, ReasonSecretShow},
		{"display ospf interface", Approval, ReasonSecretShow},
		{"display ike keychain", Approval, ReasonSecretShow},
		{"display interface brief", ReadOnly, ""},
		{"display ospf peer", ReadOnly, ""},
	})
}
