package agentproto

import "testing"

func TestCibleWeb(t *testing.T) {
	bons := map[string]string{
		"10.0.0.1":                    "http://10.0.0.1/",
		" 192.168.1.1:8080/ui?a=1 ":   "http://192.168.1.1:8080/ui?a=1",
		"https://172.16.4.2":          "https://172.16.4.2/",
		"https://10.1.2.3:443/x#frag": "https://10.1.2.3/x",
		"http://10.1.2.3:80":          "http://10.1.2.3/",
		"https://[fd00::1]:8443/":     "https://[fd00::1]:8443/",
		"HTTP://10.0.0.1/":            "http://10.0.0.1/",
		// Any literal address the box routes to, public ones included.
		"http://74.95.233.166/":      "http://74.95.233.166/",
		"8.8.8.8":                    "http://8.8.8.8/",
		"https://[2606:4700::1111]/": "https://[2606:4700::1111]/",
		"100.64.0.1:8080":            "http://100.64.0.1:8080/",
	}
	for saisie, attendu := range bons {
		if c, ok := CibleWeb(saisie); !ok || c != attendu {
			t.Errorf("CibleWeb(%q) = %q, %v ; attendu %q", saisie, c, ok, attendu)
		}
	}
	for _, saisie := range []string{"", "switch.local", "http://example.com/", "127.0.0.1", "169.254.1.1",
		"http://[::1]/", "http://[fe80::1]/", "http://224.0.0.1/", "http://[ff02::1]/", "http://0.0.0.0/", "http://[::]/",
		"http://255.255.255.255/", "http://admin:x@74.95.233.166/", "http://user@8.8.8.8/",
		"ftp://10.0.0.1/", "file:///etc/passwd", "http://admin:x@10.0.0.1/", "http://10.0.0.1:0/", "http://10.0.0.1:70000/",
		"javascript:alert(1)", "http://::ffff:10.0.0.1/", "http://10.0.0.1/ x", "chrome://settings", "http://010.0.0.1/"} {
		if c, ok := CibleWeb(saisie); ok {
			t.Errorf("CibleWeb(%q) acceptée : %q", saisie, c)
		}
	}
}

func TestHoteWebPermis(t *testing.T) {
	for _, h := range []string{"10.0.0.1:80", "192.168.0.9:8443", "[fd00::1]:443", "74.95.233.166:80", "8.8.8.8:53", "[2606:4700::1111]:443"} {
		if _, ok := HoteWebPermis(h); !ok {
			t.Errorf("%s refusé", h)
		}
	}
	for _, h := range []string{"example.com:443", "127.0.0.1:80", "10.0.0.1", "0.0.0.0:80", "224.0.0.1:80", "[ff02::1]:80", "[fe80::1]:80", "255.255.255.255:80", "10.0.0.1:0", "[::1]:80", "169.254.169.254:80", "[::ffff:10.0.0.1]:80"} {
		if _, ok := HoteWebPermis(h); ok {
			t.Errorf("%s admis", h)
		}
	}
}

func TestTailleWeb(t *testing.T) {
	if l, h := TailleWeb(0, 0); l != LargeurWebDefaut || h != HauteurWebDefaut {
		t.Errorf("défaut : %d×%d", l, h)
	}
	if l, h := TailleWeb(100, 5000); l != LargeurWebMin || h != HauteurWebMax {
		t.Errorf("bornes : %d×%d", l, h)
	}
}
