package screenhost

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// cameraServer stands in for an Axis camera: its page loads without a
// credential, its scripts' requests (calls) to the API ask for scheme;
// rec sees what it received.
func cameraServer(t *testing.T, rec *seen, scheme string, calls int) *httptest.Server {
	t.Helper()
	var script strings.Builder
	for i := 0; i < calls; i++ {
		fmt.Fprintf(&script, `fetch('/axis-cgi/param.cgi?%d').then(r => r.text()).then(t => document.getElementById('r%d').textContent = t);`, i, i)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch r.URL.Path {
		case "/camera/index.html":
			var b strings.Builder
			b.WriteString("<h1>camera</h1>")
			for i := 0; i < calls; i++ {
				fmt.Fprintf(&b, "<p id=r%d>?</p>", i)
			}
			fmt.Fprintf(&b, "<script>%s</script>", script.String())
			w.Write([]byte(b.String()))
		case "/favicon.ico":
			http.NotFound(w, r)
		default:
			if good(r, scheme, "AXIS_ACCC8E") {
				w.Write([]byte("params-ok"))
				return
			}
			challengeOf(w, scheme, "AXIS_ACCC8E")
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestChromiumAuthSubresource: a page that loads freely and whose scripts'
// requests ask for an HTTP authentication (an Axis camera's API, Basic or
// Digest): the page's state names it as a document's, the credential sent
// answers every request waiting on it, while paused or once left to the
// browser's own box.
func TestChromiumAuthSubresource(t *testing.T) {
	for _, scheme := range []string{"basic", "digest"} {
		t.Run(scheme+" paused", func(t *testing.T) {
			rec := &seen{}
			srv := cameraServer(t, rec, scheme, 3)
			b := startChromium(t, "about:blank")
			open(b, srv.URL+"/camera/index.html")
			chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
			if s := b.state(); s.Realm != "AXIS_ACCC8E" {
				t.Fatalf("state %+v", s)
			}
			// Every call is paused, none given to the browser's box.
			time.Sleep(2 * time.Second)
			if s := b.state(); s.Auth != srv.URL {
				t.Fatalf("state %+v; %s", s, rec)
			}
			if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
				t.Fatalf("auth: %s", got)
			}
			chromiumUntil(t, b, "answered", func(s screenproto.State) bool { return s.Auth == "" })
			deadline := time.Now().Add(10 * time.Second)
			for v := ""; v != "camera\n\nparams-ok\n\nparams-ok\n\nparams-ok"; v = evaluate(t, b, "document.body.innerText") {
				if time.Now().After(deadline) {
					t.Fatalf("body %q; %s", v, rec)
				}
				time.Sleep(100 * time.Millisecond)
			}
			if s := b.state(); s.URL != srv.URL+"/camera/index.html" {
				t.Errorf("page moved: %+v", s)
			}
		})
		t.Run(scheme+" left to the browser", func(t *testing.T) {
			withAuthTimes(t, time.Second, 30*time.Second)
			rec := &seen{}
			srv := cameraServer(t, rec, scheme, 3)
			b := startChromium(t, "about:blank")
			open(b, srv.URL+"/camera/index.html")
			chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
			time.Sleep(3 * time.Second)
			if s := b.state(); s.Auth != srv.URL {
				t.Fatalf("forgotten: %+v", s)
			}
			if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
				t.Fatalf("auth: %s", got)
			}
			deadline := time.Now().Add(15 * time.Second)
			for v := ""; strings.Count(v, "params-ok") != 3; v = evaluate(t, b, "document.body.innerText") {
				if time.Now().After(deadline) {
					t.Fatalf("body %q, state %+v; %s", v, b.state(), rec)
				}
				time.Sleep(100 * time.Millisecond)
			}
			// The page asked again in place, not the API's address.
			if s := b.state(); s.URL != srv.URL+"/camera/index.html" || s.Auth != "" {
				t.Errorf("state %+v", s)
			}
			if h := chromiumHistory(t, b); len(h) != 2 {
				t.Errorf("history %v", h)
			}
		})
	}
	t.Run("wrong credential asked again", func(t *testing.T) {
		rec := &seen{}
		srv := cameraServer(t, rec, "digest", 3)
		b := startChromium(t, "about:blank")
		open(b, srv.URL+"/camera/index.html")
		chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
		time.Sleep(time.Second)
		if got := signIn(b, srv.URL, "wrong"); got != screenproto.FillDone {
			t.Fatalf("wrong: %s", got)
		}
		chromiumUntil(t, b, "asked again", func(s screenproto.State) bool { return s.Auth == srv.URL })
		n0, _ := rec.counts()
		time.Sleep(3 * time.Second)
		// No loop: each call tried the credential once at most.
		if n1, auth := rec.counts(); n1 != n0 || auth > 3 {
			t.Fatalf("%d -> %d requests, %d with a credential: %s", n0, n1, auth, rec)
		}
		if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
			t.Fatalf("right: %s", got)
		}
		deadline := time.Now().Add(15 * time.Second)
		for v := ""; strings.Count(v, "params-ok") != 3; v = evaluate(t, b, "document.body.innerText") {
			if time.Now().After(deadline) {
				t.Fatalf("body %q, state %+v; %s", v, b.state(), rec)
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
}
