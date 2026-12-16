package screenproto

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestControlRequest: a control request names a session by its token and
// carries no page; mixing both, or a bad token, is refused.
func TestControlRequest(t *testing.T) {
	tok, _ := NewToken()
	var b bytes.Buffer
	if err := WriteRequest(&b, Request{Control: tok}); err != nil {
		t.Fatal(err)
	}
	d, err := ReadRequest(reader(b.String()))
	if err != nil || d.Control != tok || d.URL != "" {
		t.Fatalf("%+v %v", d, err)
	}
	for _, line := range []string{
		`{"control":"short"}`,
		`{"control":"` + tok + `","url":"http://10.0.0.1/"}`,
		`{"control":"` + tok + `","token":"` + tok + `"}`,
		`{"url":"http://10.0.0.1/","token":"` + tok + `","long_url":true}`,
	} {
		if _, err := ReadRequest(reader(line + "\n")); err == nil {
			t.Errorf("%s accepted", line)
		}
	}
}

// TestControlRequestLongURL: a hub asks for addresses beyond MaxURL; an
// older relais-screen, which ignores the field, still reads the request.
func TestControlRequestLongURL(t *testing.T) {
	tok, _ := NewToken()
	var b bytes.Buffer
	WriteRequest(&b, Request{Control: tok, LongURL: true})
	d, err := ReadRequest(reader(b.String()))
	if err != nil || d.Control != tok || !d.LongURL {
		t.Fatalf("%+v %v", d, err)
	}
	var old struct {
		Control string `json:"control"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(b.Bytes()), &old); err != nil || old.Control != tok {
		t.Errorf("older reader: %+v %v", old, err)
	}
}

// TestEventLongURL: an address up to MaxLongURL, cut or not, passes even
// when its JSON escapes it six times over.
func TestEventLongURL(t *testing.T) {
	for _, u := range []string{"https://192.168.1.1/?" + strings.Repeat("&", MaxLongURL-21), "https://192.168.1.1/" + strings.Repeat("a", MaxLongURL-20)} {
		var b bytes.Buffer
		WriteEvent(&b, Event{State: &State{URL: u, Cut: true}})
		got, err := ReadEvent(reader(b.String()))
		if err != nil || got.State.URL != u || !got.State.Cut {
			t.Errorf("%d bytes: %v", len(u), err)
		}
	}
	var b bytes.Buffer
	WriteEvent(&b, Event{State: &State{URL: strings.Repeat("a", MaxLongURL+1)}})
	if _, err := ReadEvent(reader(b.String())); err == nil {
		t.Error("beyond MaxLongURL accepted")
	}
}

// TestResponseFeatures: relais-screen announces its features; an older one
// answers {} and announces none; a refusal stays an error.
func TestResponseFeatures(t *testing.T) {
	var b bytes.Buffer
	if err := WriteReady(&b, FeatureControl); err != nil {
		t.Fatal(err)
	}
	f, err := ReadReady(reader(b.String()))
	if err != nil || len(f) != 1 || f[0] != FeatureControl {
		t.Fatalf("%v %v", f, err)
	}
	if f, err := ReadReady(reader("{}\n")); err != nil || len(f) != 0 {
		t.Fatalf("old relais-screen: %v %v", f, err)
	}
	if _, err := ReadReady(reader(`{"error":"busy"}` + "\n")); err == nil || err.Error() != ReasonBusy {
		t.Fatalf("refusal: %v", err)
	}
	// An older hub reads the announce as a mere "ready".
	if err := ReadResponse(reader(b.String())); err != nil {
		t.Fatal(err)
	}
}

func TestCommandRoundTrip(t *testing.T) {
	for _, c := range []Command{
		{Op: OpBack}, {Op: OpForward}, {Op: OpReload}, {Op: OpStop},
		{Op: OpNavigate, URL: "https://192.168.1.1/login"},
		{Op: OpFill, Origin: "https://192.168.1.1", User: "admin", Password: "p@ss \"word\""},
		{Op: OpFill, Origin: "http://[fd00::1]:8080", Password: "x"},
	} {
		var b bytes.Buffer
		if err := WriteCommand(&b, c); err != nil {
			t.Fatal(err)
		}
		got, err := ReadCommand(reader(b.String()))
		if err != nil || got != c {
			t.Errorf("%+v: %+v %v", c, got, err)
		}
	}
}

// TestCommandRefused: unknown operations, addresses outside the rule of
// the screen, origins that are not one, oversized values.
func TestCommandRefused(t *testing.T) {
	for _, line := range []string{
		`x`,
		`{"op":"close"}`,
		`{"op":"navigate"}`,
		`{"op":"navigate","url":"javascript:alert(1)"}`,
		`{"op":"navigate","url":"http://example.com/"}`,
		`{"op":"navigate","url":"http://127.0.0.1/"}`,
		`{"op":"navigate","url":"192.168.1.1"}`,
		`{"op":"fill","origin":"https://192.168.1.1/path","password":"x"}`,
		`{"op":"fill","origin":"https://example.com","password":"x"}`,
		`{"op":"fill","origin":"ftp://192.168.1.1","password":"x"}`,
		`{"op":"fill","origin":"https://192.168.1.1"}`,
		`{"op":"fill","origin":"https://192.168.1.1","password":"` + strings.Repeat("x", MaxSecret+1) + `"}`,
		`{"op":"back","password":"x"}`,
	} {
		if _, err := ReadCommand(reader(line + "\n")); err == nil {
			t.Errorf("%.80s accepted", line)
		}
	}
}

func TestEventRoundTrip(t *testing.T) {
	for _, e := range []Event{
		{State: &State{URL: "https://192.168.1.1/#/status", Back: true, Loading: true, Unverified: true}},
		{Fill: FillDone}, {Fill: FillOrigin}, {Fill: FillNoField},
	} {
		var b bytes.Buffer
		if err := WriteEvent(&b, e); err != nil {
			t.Fatal(err)
		}
		got, err := ReadEvent(reader(b.String()))
		if err != nil || (e.State != nil) != (got.State != nil) || e.State != nil && *got.State != *e.State || got.Fill != e.Fill {
			t.Errorf("%+v: %+v %v", e, got, err)
		}
	}
	for _, line := range []string{`{}`, `{"fill":"maybe"}`, `{"state":{"url":"` + strings.Repeat("a", MaxLongURL+1) + `"}}`} {
		if _, err := ReadEvent(reader(line + "\n")); err == nil {
			t.Errorf("%.60s accepted", line)
		}
	}
}

// TestOrigin: the origin of a page address, as the page itself sees it.
func TestOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://192.168.1.1/a?b#c":     "https://192.168.1.1",
		"http://192.168.1.1:8080/":      "http://192.168.1.1:8080",
		"https://192.168.1.1:443/":      "https://192.168.1.1",
		"http://[fd00::1]/x":            "http://[fd00::1]",
		"about:blank":                   "",
		"chrome-error://chromewebdata/": "",
		"https://user@192.168.1.1/":     "",
	} {
		if got := Origin(in); got != want {
			t.Errorf("Origin(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAuthCommand: OpAuth carries the origin of the challenge and the
// credential, under the rules of OpFill.
func TestAuthCommand(t *testing.T) {
	c := Command{Op: OpAuth, Origin: "http://192.168.1.1:9091", User: "admin", Password: "secret"}
	var b bytes.Buffer
	WriteCommand(&b, c)
	if got, err := ReadCommand(reader(b.String())); err != nil || got != c {
		t.Fatalf("%+v %v", got, err)
	}
	for _, line := range []string{
		`{"op":"auth","origin":"http://192.168.1.1:9091/x","password":"x"}`,
		`{"op":"auth","origin":"http://192.168.1.1:9091"}`,
		`{"op":"auth","origin":"http://example.com","password":"x"}`,
		`{"op":"auth","origin":"http://192.168.1.1","url":"http://192.168.1.1/","password":"x"}`,
	} {
		if _, err := ReadCommand(reader(line + "\n")); err == nil {
			t.Errorf("%.80s accepted", line)
		}
	}
}

// TestEventAuth: a state names the origin and the realm of an HTTP
// authentication the page asks for; an origin that is not one, or an
// oversized realm, is refused.
func TestEventAuth(t *testing.T) {
	s := State{URL: "http://192.168.1.1:9091/transmission/web/", Auth: "http://192.168.1.1:9091", Realm: "Transmission"}
	var b bytes.Buffer
	WriteEvent(&b, Event{State: &s})
	if got, err := ReadEvent(reader(b.String())); err != nil || *got.State != s {
		t.Fatalf("%+v %v", got, err)
	}
	for _, x := range []State{
		{URL: "http://192.168.1.1/", Auth: "http://192.168.1.1/x"},
		{URL: "http://192.168.1.1/", Auth: "javascript:1"},
		{URL: "http://192.168.1.1/", Realm: "r"},
		{URL: "http://192.168.1.1/", Auth: "http://192.168.1.1", Realm: strings.Repeat("r", MaxRealm+1)},
	} {
		b.Reset()
		WriteEvent(&b, Event{State: &x})
		if _, err := ReadEvent(reader(b.String())); err == nil {
			t.Errorf("%+.80v accepted", x)
		}
	}
}

// TestReleaseCommand: OpRelease names the origin of the challenge it
// gives to the browser, and nothing else.
func TestReleaseCommand(t *testing.T) {
	c := Command{Op: OpRelease, Origin: "http://192.168.1.1:9091"}
	var b bytes.Buffer
	WriteCommand(&b, c)
	if got, err := ReadCommand(reader(b.String())); err != nil || got != c {
		t.Fatalf("%+v %v", got, err)
	}
	for _, line := range []string{
		`{"op":"auth-release"}`,
		`{"op":"auth-release","origin":"http://192.168.1.1:9091/x"}`,
		`{"op":"auth-release","origin":"http://192.168.1.1:9091","password":"x"}`,
		`{"op":"auth-release","origin":"http://192.168.1.1:9091","user":"x"}`,
	} {
		if _, err := ReadCommand(reader(line + "\n")); err == nil {
			t.Errorf("%.80s accepted", line)
		}
	}
}
