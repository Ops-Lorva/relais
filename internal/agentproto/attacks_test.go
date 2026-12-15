package agentproto

import "testing"

// TestAddressAttacks: unusual or deceptive forms of local addresses,
// through the input (CibleWeb), the browser's host (HoteWebPermis) and the
// tcp target (CibleValide).
func TestAddressAttacks(t *testing.T) {
	for _, saisie := range []string{
		"0177.0.0.1", "http://0177.0.0.1/", "2130706433", "http://2130706433/", "127.1", "http://127.1/", "0x7f.1", "http://0x7f.0.0.1/",
		"http://[::ffff:127.0.0.1]/", "http://[::127.0.0.1]/", "http://[64:ff9b::7f00:1]/", "http://[2002:7f00:1::1]/", "http://[::ffff:7f00:1]/", "http://[::ffff:169.254.169.254]/", "http://[::ffff:8.8.8.8]/",
		"http://[fe80::1%eth0]/", "http://[fe80::1%25eth0]/", "http://[fd00::1%25eth0]/", "http://[2606:4700::1111%25eth0]/",
		"localhost", "http://localhost/", "http://LOCALHOST:80/", "http://localhost./",
		"http://127.0.0.1/", "http://127.255.255.254/", "http://127.0.0.2:8080/", "http://[::1]/", "http://0.0.0.0/", "http://0/", "http://[::]/",
		"http://169.254.169.254/latest/meta-data/", "http://169.254.0.1/", "http://[fe80::a9fe:a9fe]/",
		"http://224.0.0.251/", "http://239.255.255.250/", "http://[ff02::fb]/", "http://255.255.255.255/",
		"http://8.8.8.8@127.0.0.1/", "http://127.0.0.1@8.8.8.8/", "http://:@8.8.8.8/", "http://8.8.8.8:80@127.0.0.1/",
		"http://8.8.8.8\\@127.0.0.1/", "http://8.8.8.8%2f@127.0.0.1/",
		"ftp://8.8.8.8/", "file:///etc/passwd", "gopher://8.8.8.8/", "ws://8.8.8.8/", "wss://8.8.8.8/", "data:text/html,x", "view-source:http://8.8.8.8/",
		"//8.8.8.8/", "http:8.8.8.8", "http:///8.8.8.8", "http://8.8.8.8:80:80/", "http://8.8.8.8:/x?y",
		"http://8.8.8.8.nip.io/", "http://8.8.8.8./", "http://８.８.８.８/", "http://8.8.8.8\x00/", "http://8.8.8.8\n127.0.0.1/",
	} {
		if c, ok := CibleWeb(saisie); ok {
			// 8.8.8.8:/x?y is a legitimate canonical form of a public address.
			if saisie == "http://8.8.8.8:/x?y" && c == "http://8.8.8.8/x?y" {
				continue
			}
			t.Errorf("CibleWeb(%q) accepted: %q", saisie, c)
		}
	}
	for _, h := range []string{
		"127.0.0.1:80", "127.1:80", "0177.0.0.1:80", "2130706433:80", "0x7f.1:80", "localhost:80", "[::ffff:127.0.0.1]:80",
		"[::ffff:8.8.8.8]:80", "[fe80::1%eth0]:80", "[fd00::1%eth0]:80", "169.254.169.254:80", "224.0.0.1:80", "255.255.255.255:80", "0.0.0.0:80",
		"8.8.8.8:0", "8.8.8.8:65536", "8.8.8.8:-1", "8.8.8.8", "8.8.8.8:", ":80", "user@8.8.8.8:80", "8.8.8.8:80/x",
	} {
		if _, ok := HoteWebPermis(h); ok {
			t.Errorf("HoteWebPermis(%q) allowed", h)
		}
	}
	for _, c := range []string{
		"127.0.0.1:2222", "[::1]:22", "0.0.0.0:22", "169.254.169.254:80", "[fe80::1]:22", "224.0.0.1:22", "255.255.255.255:22",
		"[::ffff:8.8.8.8]:80", "08.8.8.8:80", "8.8.8.8", "8.8.8.8:0", "localhost:22", "8.8.8.8:80 ", " 8.8.8.8:80", "[fe80::1%eth0]:22",
	} {
		if CibleValide(c) {
			t.Errorf("CibleValide(%q) allowed", c)
		}
	}
}
