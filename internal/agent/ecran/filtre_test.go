package ecran

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestFiltrePermis(t *testing.T) {
	f := &Filtre{interdits: []netip.Prefix{netip.MustParsePrefix("10.99.0.0/24"), netip.MustParsePrefix("192.168.1.5/32")}}
	for hote, attendu := range map[string]bool{
		"192.168.1.1:80": true, "10.0.0.1:8443": true, "[fd00::1]:443": true,
		"8.8.8.8:443": true, "74.95.233.166:80": true, "[2606:4700::1111]:443": true,
		"192.168.1.5:80": false, "10.99.0.1:443": false, "127.0.0.1:80": false, "example.com:443": false,
		"169.254.169.254:80": false, "[::1]:80": false, "10.0.0.1": false, "224.0.0.1:80": false,
	} {
		if f.Permis(hote) != attendu {
			t.Errorf("Permis(%s) = %v", hote, !attendu)
		}
	}
}

// The filter refuses with 403 a name, loopback and link-local, in clear
// as with CONNECT, without dialling anything.
func TestFiltreRefuse(t *testing.T) {
	f, err := EcouterFiltre(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mandataire, _ := url.Parse("http://" + f.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(mandataire)}}
	for _, u := range []string{"http://example.com/", "http://127.0.0.1:1/", "http://169.254.169.254/latest/"} {
		rep, err := client.Get(u)
		if err != nil {
			t.Fatalf("%s : %v", u, err)
		}
		corps, _ := io.ReadAll(rep.Body)
		rep.Body.Close()
		if rep.StatusCode != http.StatusForbidden || !strings.Contains(string(corps), "Relais") {
			t.Errorf("%s : %d %q", u, rep.StatusCode, corps)
		}
	}
	for _, hote := range []string{"example.com:443", "127.0.0.1:22", "[fe80::1]:443"} {
		c, err := net.Dial("tcp", f.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", hote, hote)
		rep, err := http.ReadResponse(bufio.NewReader(c), nil)
		c.Close()
		if err != nil || rep.StatusCode != http.StatusForbidden {
			t.Errorf("CONNECT %s : %v %v", hote, rep, err)
		}
	}
}

func TestLireDemande(t *testing.T) {
	lire := func(s string) (Demande, []netip.Prefix, error) {
		return LireDemande(bufio.NewReader(strings.NewReader(s + "\n")))
	}
	d, interdits, err := lire(`{"url":"https://10.0.0.1/","largeur":5000,"hauteur":10,"interdits":["10.9.0.3/24"]}`)
	if err != nil || d.Largeur != 1920 || d.Hauteur != 480 || len(interdits) != 1 || interdits[0].String() != "10.9.0.0/24" {
		t.Fatalf("%+v %v %v", d, interdits, err)
	}
	for _, s := range []string{`{"url":"http://example.com/"}`, `{"url":"10.0.0.1"}`, `{"url":"file:///etc/passwd"}`, `{}`, `x`,
		`{"url":"http://10.0.0.1/","interdits":["zz"]}`} {
		if _, _, err := lire(s); err == nil {
			t.Errorf("%s acceptée", s)
		}
	}
}
