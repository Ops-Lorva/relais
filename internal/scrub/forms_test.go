package scrub

import "testing"

// TestMoreSecretForms: SNMP hosts, HSRP, VRRP and other authentication
// strings, server keys, wireless keys, and the outputs that print a
// password, a key or a community after a colon (the auditor's cases).
func TestMoreSecretForms(t *testing.T) {
	s := New()
	for in, want := range map[string]string{
		"snmp-server host 10.0.0.1 version 2c QXcomm":                       "snmp-server host 10.0.0.1 version 2c " + Mask,
		"snmp-server host 10.1.1.1 traps version 2c QXcomm":                 "snmp-server host 10.1.1.1 traps version 2c " + Mask,
		"snmp-server host 10.1.1.1 informs version 3 auth QXuser":           "snmp-server host 10.1.1.1 informs version 3 auth " + Mask,
		"snmp-server host 10.1.1.1 QXcomm":                                  "snmp-server host 10.1.1.1 " + Mask,
		"snmp-server host 10.1.1.1 vrf MGMT version 2c QXcomm udp-port 162": "snmp-server host 10.1.1.1 vrf MGMT version 2c " + Mask + " udp-port 162",
		"snmp-server host 10.0.0.1 use-vrf default":                         "snmp-server host 10.0.0.1 use-vrf default",
		" standby 1 authentication QXhsrp":                                  " standby 1 authentication " + Mask,
		" standby 1 authentication text QXhsrp":                             " standby 1 authentication text " + Mask,
		" standby 1 authentication md5 key-string QXhsrp":                   " standby 1 authentication md5 key-string " + Mask,
		" standby 1 authentication md5 key-string 7 QXhsrp":                 " standby 1 authentication md5 key-string 7 " + Mask,
		" glbp 1 authentication text QXglbp":                                " glbp 1 authentication text " + Mask,
		" vrrp 1 authentication text QXvrrp":                                " vrrp 1 authentication text " + Mask,
		"  authentication text QXvrrp":                                      "  authentication text " + Mask,
		" ip ospf authentication-key 7 QXospf":                              " ip ospf authentication-key 7 " + Mask,
		" ip ospf authentication message-digest":                            " ip ospf authentication message-digest",
		" ip authentication mode eigrp 1 md5":                               " ip authentication mode eigrp 1 md5",
		"aaa authentication login default group tacacs+ local":              "aaa authentication login default group tacacs+ local",
		" neighbor 10.0.0.1 password 7 QXbgp":                               " neighbor 10.0.0.1 password 7 " + Mask,
		" client 10.1.1.1 server-key 0 QXcoa":                               " client 10.1.1.1 server-key 0 " + Mask,
		" server-key 7 QXcoa":                                               " server-key 7 " + Mask,
		"  key-string QXkey":                                                "  key-string " + Mask,
		" pre-shared-key QXpsk":                                             " pre-shared-key " + Mask,
		" security wpa akm psk set-key ascii 0 QXwifi":                      " security wpa akm psk set-key ascii 0 " + Mask,
		"VTP Password: QXvtp":                                               "VTP Password: " + Mask,
		"Password: QXpass":                                                  "Password: " + Mask,
		"  Key : QXkey":                                                     "  Key : " + Mask,
		"  Global Encryption Key : QXrad":                                   "  Global Encryption Key : " + Mask,
		"Community: QXcomm":                                                 "Community: " + Mask,
		"groupname: QXcomm                          security model:v1":      "groupname: " + Mask + "                          security model:v1",
		"Authentication text \"QXhsrp\"":                                    "Authentication text \"" + Mask + "\"",
		"  Authentication text, string \"QXhsrp\"":                          "  Authentication text, string \"" + Mask + "\"",
		"Password:": "Password:",
	} {
		if got := s.Line(in); got != want {
			t.Errorf("Line(%q)\n got  %q\n want %q", in, got, want)
		}
	}
}
