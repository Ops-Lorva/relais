package ecranweb

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
	"time"
)

// reviewSecret is the password of the acceptance test that got through
// the first masking.
const reviewSecret = `Aa~*1!(x)'"<> é+ &=%`

// TestMaskReview: the two addresses the acceptance test got.
func TestMaskReview(t *testing.T) {
	for _, address := range []string{
		// A GET form, as Chromium encodes it.
		"https://192.168.1.1/echo?username=admin&password=Aa%7E*1%21%28x%29%27%22%3C%3E+%C3%A9%2B+%26%3D%25",
		// history.replaceState('/hostile?pw=' + encodeURIComponent(p)).
		"https://192.168.1.1/hostile?pw=Aa~*1!(x)%27%22%3C%3E%20%C3%A9%2B%20%26%3D%25",
	} {
		got := maskIn(address, []string{reviewSecret})
		if !strings.Contains(got, masked) || strings.Contains(got, "%C3%A9") || strings.Contains(got, "Aa") {
			t.Errorf("%s\n -> %s", address, got)
		}
	}
	// The rest of the address stays.
	got := maskIn("https://192.168.1.1/echo?username=admin&password=Aa%7E*1%21%28x%29%27%22%3C%3E+%C3%A9%2B+%26%3D%25&next=1", []string{reviewSecret})
	if got != "https://192.168.1.1/echo?username=admin&password="+masked+"&next=1" {
		t.Error(got)
	}
}

// encodings returns s in the forms a page or a browser may give it in an
// address.
func encodings(s string) map[string]string {
	all := func(s string, digits string) string {
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			fmt.Fprintf(&b, "%%%c%c", digits[s[i]>>4], digits[s[i]&15])
		}
		return b.String()
	}
	component := strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*", "%7E", "~").Replace(url.QueryEscape(s))
	return map[string]string{
		"raw":             s,
		"query":           url.QueryEscape(s),
		"path":            url.PathEscape(s),
		"component":       component,
		"all upper":       all(s, "0123456789ABCDEF"),
		"all lower":       all(s, "0123456789abcdef"),
		"double":          url.QueryEscape(url.QueryEscape(s)),
		"double path":     url.PathEscape(url.PathEscape(s)),
		"base64":          base64.StdEncoding.EncodeToString([]byte(s)),
		"base64 url":      base64.URLEncoding.EncodeToString([]byte(s)),
		"base64 raw url":  base64.RawURLEncoding.EncodeToString([]byte(s)),
		"base64 in query": url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(s))),
	}
}

// TestMaskEncodings: random passwords × encodings × places in the
// address (query, path, fragment, userinfo).
func TestMaskEncodings(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	const alphabet = "abcXYZ019 ~!*'()\"<>+&=%#?/@:;,é€\t"
	runes := []rune(alphabet)
	for n := 0; n < 300; n++ {
		var b strings.Builder
		for l := 8 + r.IntN(24); l > 0; l-- {
			b.WriteRune(runes[r.IntN(len(runes))])
		}
		secret := b.String()
		for name, e := range encodings(secret) {
			for _, address := range []string{
				"https://192.168.1.1/a?u=admin&p=" + e + "&z=1",
				"https://192.168.1.1/a/" + e + "/b",
				"https://192.168.1.1/a#" + e,
				"https://admin:" + e + "@192.168.1.1/",
			} {
				got := maskIn(address, []string{secret})
				if !strings.Contains(got, masked) || strings.Contains(got, e) {
					t.Fatalf("%q, %s:\n%s\n-> %s", secret, name, address, got)
				}
			}
		}
	}
}

// TestMaskBase64Inside: the password inside a base64 blob, at any
// alignment.
func TestMaskBase64Inside(t *testing.T) {
	secret := "Tr0ub4dor&3-long"
	for prefix := 0; prefix < 3; prefix++ {
		blob := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("u", 5+prefix) + ":" + secret + ";x"))
		got := maskIn("https://192.168.1.1/?t="+url.QueryEscape(blob), []string{secret})
		if !strings.Contains(got, masked) {
			t.Errorf("alignment %d: %s", prefix, got)
		}
	}
}

// TestMaskKeepsOthers: an address without the password is unchanged.
func TestMaskKeepsOthers(t *testing.T) {
	for _, address := range []string{
		"https://192.168.1.1/app/settings/network#wan",
		"http://10.0.0.2:8080/cgi-bin/luci?stok=abc%20def",
	} {
		if got := maskIn(address, []string{reviewSecret, "Tr0ub4dor&3"}); got != address {
			t.Errorf("%s -> %s", address, got)
		}
	}
}

// TestMaskBounded: a long password in a long address stays quick.
func TestMaskBounded(t *testing.T) {
	secret := strings.Repeat("é%+", 340)
	address := "https://192.168.1.1/?" + strings.Repeat("%C3%A9%25%2B", 170)
	secrets := make([]string, maxMasks)
	for i := range secrets {
		secrets[i] = fmt.Sprint(i, secret)
	}
	start := time.Now()
	maskIn(address, secrets)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("%v", d)
	}
}

// TestMaskShortSecrets: a short password is never looked for in the
// scheme nor in the host:port shown; the user info, the path and the
// query stay masked.
func TestMaskShortSecrets(t *testing.T) {
	for _, c := range []struct{ secret, address, want string }{
		{"e", "https://10.0.0.1/echo?user=admin", "https://10.0.0.1/" + masked + "cho?us" + masked + "r=admin"},
		{"10", "https://10.0.0.1:8443/x?p=10", "https://10.0.0.1:8443/x?p=" + masked},
		{"10", "https://admin:10@10.0.0.1/", "https://admin:" + masked + "@10.0.0.1/"},
		{"ttp", "http://10.0.0.1/ttp", "http://10.0.0.1/" + masked},
	} {
		if got := maskIn(c.address, []string{c.secret}); got != c.want {
			t.Errorf("%q in %s: %s", c.secret, c.address, got)
		}
	}
	// A long one is, in any case: the browser lowers the host.
	if got := maskIn("https://tr0ub4dorx.example/", []string{"Tr0ub4dorX"}); got != "https://"+masked+".example/" {
		t.Error(got)
	}
}

// TestMaskBase64Short: a 6-byte password, at the three alignments.
func TestMaskBase64Short(t *testing.T) {
	secret := "Tr0ub4"
	for prefix := 0; prefix < 3; prefix++ {
		blob := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("u", 5+prefix) + ":" + secret + ";x"))
		if got := maskIn("https://192.168.1.1/?t="+blob, []string{secret}); !strings.Contains(got, masked) {
			t.Errorf("alignment %d: %s", prefix, got)
		}
	}
}

// TestMaskTriple: encoded three times, still found.
func TestMaskTriple(t *testing.T) {
	e := url.QueryEscape(url.QueryEscape(url.QueryEscape(reviewSecret)))
	if got := maskIn("https://192.168.1.1/?p="+e, []string{reviewSecret}); got != "https://192.168.1.1/?p="+masked {
		t.Error(got)
	}
}

// TestDisplayCut: the review's case, a long hidden field before the
// password, at lengths around the cut: never a piece of the value, from a
// relais-screen that gives the whole address or from an older one that
// cut it to MaxURL before the hub could mask it.
func TestDisplayCut(t *testing.T) {
	for _, n := range []int{1960, 1985, 1990, 2047, 2048, 2049} {
		raw := "https://192.168.1.1/echo?hidden=" + strings.Repeat("a", n) + "&username=admin&password=" + url.QueryEscape(reviewSecret)
		older := raw
		if len(older) > 2048 {
			older = older[:2048]
		}
		for name, d := range map[string]string{
			"whole":     displayURL(raw, false, true, []string{reviewSecret}),
			"older cut": displayURL(older, false, false, []string{reviewSecret}),
			"long cut":  displayURL(raw[:len(raw)-7], true, true, []string{reviewSecret}),
		} {
			if len(d) > 2048 || !strings.HasPrefix(d, "https://192.168.1.1/echo") {
				t.Errorf("%d %s: %d bytes %.40s", n, name, len(d), d)
			}
			if i := strings.Index(d, "password="); i >= 0 {
				if rest := d[i+len("password="):]; rest != "" && !strings.HasPrefix(rest, masked) {
					t.Errorf("%d %s: …%s", n, name, d[i:])
				}
			}
			if strings.Contains(d, "%C") || strings.Contains(d, "Aa") {
				t.Errorf("%d %s: …%s", n, name, d[max(0, len(d)-60):])
			}
		}
	}
	// A short address goes as it is.
	if d := displayURL("https://192.168.1.1/a?b=c", false, true, nil); d != "https://192.168.1.1/a?b=c" {
		t.Error(d)
	}
}
