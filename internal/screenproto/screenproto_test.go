package screenproto

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func reader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }

func TestNewToken(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewToken()
	if !ValidToken(a) || !ValidToken(b) || a == b || len(a) != 2*TokenBytes {
		t.Fatalf("tokens %q %q", a, b)
	}
	for _, s := range []string{"", "abc", strings.Repeat("g", 2*TokenBytes), strings.ToUpper(a), a + "0", " " + a[1:]} {
		if ValidToken(s) {
			t.Errorf("ValidToken(%q) = true", s)
		}
	}
}

func TestTokenLine(t *testing.T) {
	tok, _ := NewToken()
	r := reader(TokenLine(tok) + "GET / HTTP/1.1\r\n")
	got, err := ReadTokenLine(r)
	if err != nil || got != tok {
		t.Fatalf("ReadTokenLine = %q, %v", got, err)
	}
	// What follows the line stays in the reader.
	if rest, _ := r.ReadString('\n'); rest != "GET / HTTP/1.1\r\n" {
		t.Fatalf("rest %q", rest)
	}
	for _, s := range []string{"", "\n", tok, "zz\n", strings.Repeat("a", 10000) + "\n", tok + "\r\n"} {
		if _, err := ReadTokenLine(reader(s)); err == nil {
			t.Errorf("ReadTokenLine(%.40q) accepted", s)
		}
	}
}

func TestRequestRoundTrip(t *testing.T) {
	tok, _ := NewToken()
	var b bytes.Buffer
	if err := WriteRequest(&b, Request{URL: "https://10.0.0.1/", Width: 5000, Height: 10, Token: tok}); err != nil {
		t.Fatal(err)
	}
	d, err := ReadRequest(reader(b.String()))
	if err != nil || d.URL != "https://10.0.0.1/" || d.Width != 1920 || d.Height != 480 || d.Token != tok {
		t.Fatalf("%+v %v", d, err)
	}
	d, err = ReadRequest(reader(`{"url":"http://192.168.1.1/","token":"` + tok + `"}` + "\n"))
	if err != nil || d.Width != 1280 || d.Height != 800 {
		t.Fatalf("default size: %+v %v", d, err)
	}
	// A public address: the box's routing decides.
	if d, err = ReadRequest(reader(`{"url":"http://74.95.233.166/","token":"` + tok + `"}` + "\n")); err != nil || d.URL != "http://74.95.233.166/" {
		t.Fatalf("public address: %+v %v", d, err)
	}
}

func TestReadRequestRefuses(t *testing.T) {
	tok, _ := NewToken()
	for _, s := range []string{
		`{"url":"http://example.com/","token":"` + tok + `"}`,
		`{"url":"10.0.0.1","token":"` + tok + `"}`, // not canonical
		`{"url":"http://169.254.169.254/","token":"` + tok + `"}`,
		`{"url":"http://127.0.0.1/","token":"` + tok + `"}`,
		`{"url":"file:///etc/passwd","token":"` + tok + `"}`,
		`{"url":"http://10.0.0.1/"}`,
		`{"url":"http://10.0.0.1/","token":"nope"}`,
		`{}`, `x`, ``,
		`{"url":"http://10.0.0.1/` + strings.Repeat("a", MaxLine) + `","token":"` + tok + `"}`,
	} {
		if _, err := ReadRequest(reader(s + "\n")); err == nil {
			t.Errorf("%.60s accepted", s)
		}
	}
}

func TestResponseRoundTrip(t *testing.T) {
	for _, reason := range []string{"", ReasonBusy, ReasonInvalid, ReasonUnavailable, ReasonStart} {
		var b bytes.Buffer
		if err := WriteResponse(&b, reason); err != nil {
			t.Fatal(err)
		}
		r := reader(b.String() + "RFB 003.008\n")
		err := ReadResponse(r)
		if reason == "" && err != nil || reason != "" && (err == nil || err.Error() != reason) {
			t.Errorf("%q: %v", reason, err)
		}
		if rest, _ := r.ReadString('\n'); rest != "RFB 003.008\n" {
			t.Errorf("%q: rest %q", reason, rest)
		}
	}
	if err := ReadResponse(reader("garbage\n")); err == nil {
		t.Error("garbage accepted")
	}
}

func TestParseMax(t *testing.T) {
	for in, want := range map[string]int{"": DefaultMax, "1": 1, " 8 ": 8} {
		if n, err := ParseMax(in); err != nil || n != want {
			t.Errorf("ParseMax(%q) = %d, %v", in, n, err)
		}
	}
	for _, in := range []string{"0", "-1", "x", "1000"} {
		if _, err := ParseMax(in); err == nil {
			t.Errorf("ParseMax(%q) accepted", in)
		}
	}
}

func TestDefaults(t *testing.T) {
	if DefaultSocket != DefaultDir+"/screen.sock" || DefaultProxy != DefaultDir+"/proxy.sock" {
		t.Fatal(DefaultSocket, DefaultProxy)
	}
	if EnvSocket != "RELAIS_SCREEN_SOCKET" || EnvProxy != "RELAIS_SCREEN_PROXY" || EnvMax != "RELAIS_SCREEN_MAX" {
		t.Fatal(EnvSocket, EnvProxy, EnvMax)
	}
}
