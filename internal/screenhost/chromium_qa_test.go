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

// TestChromiumQASubresource: cross-origin calls never get the credential,
// a call after the answer (within authHold) is answered by the cache
// without asking again, past authHold it asks again.
func TestChromiumQASubresource(t *testing.T) {
	asOther := func(srv *httptest.Server) string { return strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) }
	t.Run("cross-origin call and cache", func(t *testing.T) {
		withAuthTimes(t, 20*time.Second, 3*time.Second)
		other, orec := crossServer(t, false)
		rec := &seen{}
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.add(r)
			switch r.URL.Path {
			case "/p":
				fmt.Fprintf(w, `<h1>cam</h1><p id=a>?</p><p id=b>?</p><p id=c>?</p><script>
fetch('/axis-cgi/a').then(r=>r.text()).then(t=>a.textContent=t);
fetch('%s/x',{mode:'no-cors'}).then(()=>{},()=>{});
setTimeout(()=>fetch('/axis-cgi/b').then(r=>r.text()).then(t=>b.textContent=t), 1500);
setTimeout(()=>fetch('/axis-cgi/c').then(r=>r.text()).then(t=>c.textContent=t), 6000);
</script>`, asOther(other))
			case "/favicon.ico":
				http.NotFound(w, r)
			default:
				realm := "R" + strings.TrimPrefix(r.URL.Path, "/axis-cgi/")
				if good(r, "digest", realm) {
					w.Write([]byte("ok"))
					return
				}
				challengeOf(w, "digest", realm)
			}
		}))
		defer srv.Close()
		b := startChromium(t, "about:blank")
		open(b, srv.URL+"/p")
		chromiumUntil(t, b, "challenge", func(s screenproto.State) bool { return s.Auth == srv.URL })
		if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
			t.Fatalf("auth %s", got)
		}
		// b (1.5 s) answered without a new challenge
		deadline := time.Now().Add(8 * time.Second)
		sawAuthAgain := false
		for time.Now().Before(deadline) {
			if evaluate(t, b, "b.textContent") == "ok" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if v := evaluate(t, b, "a.textContent+'|'+b.textContent"); v != "ok|ok" {
			t.Fatalf("a|b = %q; %s", v, rec)
		}
		if b.state().Auth != "" {
			sawAuthAgain = true
		}
		if sawAuthAgain {
			t.Errorf("cached call asked again: %+v", b.state())
		}
		// c (6 s) is past authHold (3 s): asked again
		chromiumUntil(t, b, "asked again after hold", func(s screenproto.State) bool { return s.Auth == srv.URL })
		if _, n := orec.counts(); n != 0 {
			t.Fatalf("leak to other origin: %s", orec)
		}
		if s := b.state(); s.Auth == asOther(other) {
			t.Fatalf("other origin's call was put forward: %+v", s)
		}
	})
}
