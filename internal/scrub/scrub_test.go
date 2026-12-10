package scrub

import (
	"os"
	"strings"
	"testing"
)

// In the fixtures, every secret value holds "QX", which no other text
// does.
func TestFixturesKeepNoSecret(t *testing.T) {
	for _, name := range []string{"ios_run", "aos_s_run", "aoscx_run", "comware_cur", "linux"} {
		b, err := os.ReadFile("testdata/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		in := strings.Split(string(b), "\n")
		out := strings.Split(New().Text(string(b)), "\n")
		if len(in) != len(out) {
			t.Fatalf("%s: %d lines in, %d out", name, len(in), len(out))
		}
		for i := range out {
			if strings.Contains(out[i], "QX") {
				t.Errorf("%s:%d secret kept: %q", name, i+1, out[i])
			}
			if !strings.Contains(in[i], "QX") && out[i] != in[i] && !strings.Contains(in[i], "PRIVATE KEY") {
				t.Errorf("%s:%d line without secret changed: %q -> %q", name, i+1, in[i], out[i])
			}
		}
	}
}

// TestStructureKept: only the secret token is replaced.
func TestStructureKept(t *testing.T) {
	s := New()
	for in, want := range map[string]string{
		"enable secret 9 $9$QXa$QXb":                                      "enable secret 9 " + Mask,
		"username admin privilege 15 secret 9 $9$QXc$QXd":                 "username admin privilege 15 secret 9 " + Mask,
		" password 7 QX121A0C041104":                                      " password 7 " + Mask,
		"username tech password 123QX":                                    "username tech password " + Mask,
		"snmp-server community QXpublic RO 10":                            "snmp-server community " + Mask + " RO 10",
		"crypto isakmp key QXk address 203.0.113.10":                      "crypto isakmp key " + Mask + " address 203.0.113.10",
		" pre-shared-key address 203.0.113.11 key QXk":                    " pre-shared-key address 203.0.113.11 key " + Mask,
		"ntp authentication-key 1 md5 QXntp 7":                            "ntp authentication-key 1 md5 " + Mask + " 7",
		" ip ospf message-digest-key 1 md5 7 QX56":                        " ip ospf message-digest-key 1 md5 7 " + Mask,
		`password manager user-name "admin" sha1 "QXe0c8"`:                `password manager user-name "admin" sha1 "` + Mask + `"`,
		`snmp-server community "QXpublic" operator unrestricted`:          `snmp-server community "` + Mask + `" operator unrestricted`,
		"user admin group administrators password ciphertext AQBapQXa":    "user admin group administrators password ciphertext " + Mask,
		" super password role network-admin hash $h$6$QXa$QXb==":          " super password role network-admin hash " + Mask,
		"snmp-agent community read cipher $c$3$QXc==":                     "snmp-agent community read cipher " + Mask,
		"root:$6$QXs$QXh:19700:0:99999:7:::":                              "root:" + Mask + ":19700:0:99999:7:::",
		"daemon:*:19700:0:99999:7:::":                                     "daemon:*:19700:0:99999:7:::",
		"wpa_passphrase=QXwifi":                                           "wpa_passphrase=" + Mask,
		"Community name: QXpublic":                                        "Community name: " + Mask,
		"  Community SecurityName: QXpublic":                              "  Community SecurityName: " + Mask,
		"interface GigabitEthernet1/0/1":                                  "interface GigabitEthernet1/0/1",
		"service password-encryption":                                     "service password-encryption",
		"Vlan10                 10.0.10.1       YES NVRAM  up         up": "Vlan10                 10.0.10.1       YES NVRAM  up         up",
	} {
		if got := s.Line(in); got != want {
			t.Errorf("Line(%q)\n got  %q\n want %q", in, got, want)
		}
	}
}

// TestNoFalsePositive: show ip interface brief goes through untouched.
func TestNoFalsePositive(t *testing.T) {
	b, err := os.ReadFile("testdata/ios_int_brief.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := New().Text(string(b)); got != string(b) {
		t.Fatalf("changed:\n%s", got)
	}
}

// TestPrivateKeyBlock: the body of a private key is masked whole, over
// several lines and calls; the markers stay; the state ends at END.
func TestPrivateKeyBlock(t *testing.T) {
	s := New()
	lines := []string{"before", "-----BEGIN RSA PRIVATE KEY-----", "MIIEowIBAAKCAQEA", "abcd", "-----END RSA PRIVATE KEY-----", "after"}
	var got []string
	for _, l := range lines {
		got = append(got, s.Line(l))
	}
	want := []string{"before", "-----BEGIN RSA PRIVATE KEY-----", Mask, Mask, "-----END RSA PRIVATE KEY-----", "after"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}

// TestValues: known values and their escaped forms are masked anywhere,
// including each line of a multi-line key.
func TestValues(t *testing.T) {
	s := New("p@ss w'rd", "", "en4ble", "line-one-of-key\nline-two-of-key\n")
	for in, want := range map[string]string{
		"login p@ss w'rd ok":       "login " + Mask + " ok",
		`json "p@ss w'rd"`:         `json "` + Mask + `"`,
		"url p%40ss+w%27rd":        "url " + Mask,
		`shell p@ss\ w\'rd`:        "shell " + Mask,
		"x en4ble y":               "x " + Mask + " y",
		"  line-two-of-key":        "  " + Mask,
		"nothing to see here":      "nothing to see here",
		"description en4ble-port7": "description " + Mask + "-port7",
	} {
		if got := s.Line(in); got != want {
			t.Errorf("Line(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestCommand: a command line for the journal or the page.
func TestCommand(t *testing.T) {
	if got := Command("username bob secret 0 QXhunter2"); got != "username bob secret 0 "+Mask {
		t.Fatalf("got %q", got)
	}
	if got := Command("show running-config"); got != "show running-config" {
		t.Fatalf("got %q", got)
	}
}

func TestTextKeepsLineEndings(t *testing.T) {
	in := "a\r\nenable secret 5 QX\r\n\nb"
	if got := New().Text(in); got != "a\r\nenable secret 5 "+Mask+"\r\n\nb" {
		t.Fatalf("got %q", got)
	}
}
