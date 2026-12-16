package screenhost

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// The paused HTTP authentications against a real Chromium.

func paused(s screenproto.State) bool { return s.Auth != "" && s.Loading }

// TestChromiumPause: a protected form's POST stays one POST, the history keeps
// its entries, a wrong credential is asked again once, the wait's end and
// a late credential.
func TestChromiumPause(t *testing.T) {
	logs := captureLog(t)
	t.Run("POST replayed as POST, history intact", func(t *testing.T) {
		var mu sync.Mutex
		var posts []string
		rec := &seen{}
		a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.add(r)
			w.Header().Set("Content-Type", "text/html")
			if r.URL.Path == "/form" {
				w.Write([]byte(`<form method=post action=/post><input name=q value=42></form>`))
				return
			}
			if !good(r, "basic", "P") {
				challengeOf(w, "basic", "P")
				return
			}
			body, _ := io.ReadAll(r.Body)
			if r.Method == "POST" {
				mu.Lock()
				posts = append(posts, r.Method+" "+string(body))
				mu.Unlock()
			}
			fmt.Fprintf(w, "<h1>welcome %s</h1>", r.Method)
		}))
		defer a.Close()
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/form")
		chromiumUntil(t, b, "form", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/form") && !s.Loading })
		time.Sleep(time.Second)
		before := len(chromiumHistory(t, b))
		evaluate(t, b, "document.forms[0].submit(); 'sent'")
		chromiumUntil(t, b, "paused", paused)
		if got := signIn(b, a.URL, chromiumPassword); got != screenproto.FillDone {
			t.Fatal(got)
		}
		chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading && strings.HasSuffix(s.URL, "/post") })
		time.Sleep(time.Second)
		v := evaluate(t, b, "document.body.innerText")
		h := chromiumHistory(t, b)
		mu.Lock()
		defer mu.Unlock()
		t.Logf("body %q; posts %v; history %v (before %d); %s", v, posts, h, before, rec)
		if !strings.Contains(v, "welcome POST") || len(posts) != 1 || posts[0] != "POST q=42" {
			t.Errorf("POST not replayed as POST")
		}
		if len(h) != before+1 {
			t.Errorf("history %d entries, wanted %d", len(h), before+1)
		}
		b.apply(screenproto.Command{Op: screenproto.OpBack})
		chromiumUntil(t, b, "back once", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/form") })
	})
	t.Run("wrong credential then right", func(t *testing.T) {
		rec := &seen{}
		srv := authServer(t, rec, "basic", "W", nil)
		b := startChromium(t, "about:blank")
		open(b, srv.URL+"/w/")
		chromiumUntil(t, b, "paused", paused)
		signIn(b, srv.URL, "wrong")
		chromiumUntil(t, b, "asked again", paused)
		time.Sleep(4 * time.Second)
		n, a := rec.counts()
		t.Logf("after wrong: %d requests, %d with credentials", n, a)
		if n > 4 || a != 1 {
			t.Errorf("loop? %s", rec)
		}
		if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
			t.Fatal(got)
		}
		chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading })
		time.Sleep(time.Second)
		if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "welcome") {
			t.Fatalf("%q %s", v, rec)
		}
		if h := chromiumHistory(t, b); len(h) != 2 {
			t.Errorf("history %v", h)
		}
	})
	t.Run("the wait ends, a late credential opens", func(t *testing.T) {
		withAuthTimes(t, 3*time.Second, 30*time.Second)
		rec := &seen{}
		srv := authServer(t, rec, "basic", "L", nil)
		b := startChromium(t, "about:blank")
		open(b, srv.URL+"/l/")
		chromiumUntil(t, b, "paused", paused)
		chromiumUntil(t, b, "left to the browser", func(s screenproto.State) bool { return !s.Loading })
		time.Sleep(2 * time.Second)
		if got := signIn(b, srv.URL, chromiumPassword); got != screenproto.FillDone {
			t.Fatalf("late credential: %s", got)
		}
		chromiumUntil(t, b, "opened", func(s screenproto.State) bool { return s.Auth == "" && !s.Loading })
		time.Sleep(time.Second)
		v := evaluate(t, b, "document.body.innerText")
		t.Logf("late: %q; history %v; %s", v, chromiumHistory(t, b), rec)
		if !strings.Contains(v, "welcome") {
			t.Errorf("not opened")
		}
	})
	t.Run("the default wait is about 20 s", func(t *testing.T) {
		rec := &seen{}
		srv := authServer(t, rec, "basic", "D", nil)
		b := startChromium(t, "about:blank")
		open(b, srv.URL+"/d/")
		chromiumUntil(t, b, "paused", paused)
		start := time.Now()
		chromiumUntil(t, b, "left", func(s screenproto.State) bool { return !s.Loading })
		d := time.Since(start)
		t.Logf("paused for %v", d)
		if d < 17*time.Second || d > 24*time.Second {
			t.Errorf("wait %v", d)
		}
	})
	if strings.Contains(logs.String(), chromiumPassword) || strings.Contains(logs.String(), "wrong") {
		t.Errorf("log: %s", logs)
	}
}

// TestChromiumPauseAttacks: what a paused challenge may and may not do.
func TestChromiumPauseAttacks(t *testing.T) {
	logs := captureLog(t)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<h1>plain</h1>"))
	}))
	defer plain.Close()

	t.Run("navigating away while paused: no credential for the old origin", func(t *testing.T) {
		rec := &seen{}
		a := authServer(t, rec, "basic", "A", nil)
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/a/")
		chromiumUntil(t, b, "paused", paused)
		start := time.Now()
		open(b, plain.URL+"/p")
		chromiumUntil(t, b, "plain", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/p") && !s.Loading })
		t.Logf("left the paused page in %v; state %+v", time.Since(start), b.state())
		if got := signIn(b, a.URL, chromiumPassword); got == screenproto.FillDone {
			time.Sleep(2 * time.Second)
			t.Logf("late answer to the old origin: %s; page %q; %s", got, evaluate(t, b, "location.href"), rec)
		}
		if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "plain") {
			t.Errorf("page %q", v)
		}
		if _, n := rec.counts(); n != 0 {
			t.Errorf("credential reached the old origin: %s", rec)
		}
	})

	t.Run("the rest of the browser is not frozen", func(t *testing.T) {
		rec := &seen{}
		a := authServer(t, rec, "basic", "A", nil)
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/a/")
		chromiumUntil(t, b, "paused", paused)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		start := time.Now()
		if err := b.c.call(ctx, "", "Target.createTarget", map[string]any{"url": plain.URL + "/second"}, nil); err != nil {
			t.Fatal(err)
		}
		chromiumUntil(t, b, "second tab", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/second") && !s.Loading })
		t.Logf("second tab loaded in %v", time.Since(start))
		if v := evaluate(t, b, "document.body.innerText"); !strings.Contains(v, "plain") || time.Since(start) > 3*time.Second {
			t.Errorf("second tab %q after %v", v, time.Since(start))
		}
	})

	t.Run("release of another origin frees nothing", func(t *testing.T) {
		rec := &seen{}
		a := authServer(t, rec, "basic", "A", nil)
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/a/")
		chromiumUntil(t, b, "paused", paused)
		b.apply(screenproto.Command{Op: screenproto.OpRelease, Origin: "http://127.0.0.1:1"})
		b.apply(screenproto.Command{Op: screenproto.OpRelease, Origin: strings.Replace(a.URL, "127.0.0.1", "localhost", 1)})
		time.Sleep(2 * time.Second)
		if s := b.state(); !s.Loading || s.Auth != a.URL {
			t.Fatalf("freed by another origin: %+v", s)
		}
		start := time.Now()
		b.apply(screenproto.Command{Op: screenproto.OpRelease, Origin: a.URL})
		chromiumUntil(t, b, "released", func(s screenproto.State) bool { return !s.Loading })
		t.Logf("released in %v", time.Since(start))
	})

	t.Run("two frames wait: only the one named gets it", func(t *testing.T) {
		withAuthTimes(t, 6*time.Second, 30*time.Second)
		b1, r1 := crossServer(t, false)
		b2, r2 := crossServer(t, false)
		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<h1>top</h1><iframe src="%s/i"></iframe><iframe src="%s/i"></iframe>`, b1.URL, strings.Replace(b2.URL, "127.0.0.1", "localhost", 1))
		}))
		defer page.Close()
		b := startChromium(t, "about:blank")
		open(b, page.URL+"/f")
		chromiumUntil(t, b, "a frame waits", func(s screenproto.State) bool { return s.Auth != "" })
		time.Sleep(time.Second)
		s := b.state()
		other := b1.URL
		if s.Auth == b1.URL {
			other = strings.Replace(b2.URL, "127.0.0.1", "localhost", 1)
		}
		t.Logf("waiting: %s; the other: %s", s.Auth, other)
		if got := signIn(b, other, chromiumPassword); got == screenproto.FillDone {
			t.Errorf("answered the origin that is not the page's state")
		}
		if got := signIn(b, s.Auth, chromiumPassword); got != screenproto.FillDone {
			t.Errorf("named origin: %s", got)
		}
		time.Sleep(8 * time.Second)
		_, a1 := r1.counts()
		_, a2 := r2.counts()
		t.Logf("credentials reached: server1 %d, server2 %d (state %+v)", a1, a2, b.state())
		if a1+a2 != 1 {
			t.Errorf("credentials reached %d + %d servers, wanted exactly the named one", a1, a2)
		}
	})

	t.Run("redirection during the pause", func(t *testing.T) {
		other, orec := crossServer(t, false)
		arec := &seen{}
		a := authServer(t, arec, "basic", "A", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, strings.Replace(other.URL, "127.0.0.1", "localhost", 1)+"/p", http.StatusFound)
		})
		b := startChromium(t, "about:blank")
		open(b, a.URL+"/r")
		chromiumUntil(t, b, "paused", paused)
		signIn(b, a.URL, chromiumPassword)
		chromiumUntil(t, b, "target paused", func(s screenproto.State) bool {
			return s.Auth == strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
		})
		if got := signIn(b, a.URL, chromiumPassword); got == screenproto.FillDone {
			t.Errorf("old origin accepted while the target waits")
		}
		time.Sleep(2 * time.Second)
		if _, n := orec.counts(); n != 0 {
			t.Errorf("LEAK to the redirection's target: %s", orec)
		}
	})

	// An observation, not a check: a page of hundreds of challenged frames
	// (RELAIS_CHROMIUM_HOSTILE=1; RELAIS_CHROMIUM_HOSTILE_FRAMES, 300 by
	// default; RELAIS_CHROMIUM_HOSTILE_NOFETCH=1 for the baseline without
	// the pause).
	t.Run("a hostile page that chains challenges", func(t *testing.T) {
		if os.Getenv("RELAIS_CHROMIUM_HOSTILE") == "" {
			t.Skip("RELAIS_CHROMIUM_HOSTILE not set")
		}
		withAuthTimes(t, 8*time.Second, 30*time.Second)
		var mu sync.Mutex
		hits := 0
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			if r.URL.Path == "/dos" {
				w.Header().Set("Content-Type", "text/html")
				var sb strings.Builder
				port := strings.TrimPrefix(srv.URL, "http://127.0.0.1")
				for i := 0; i < hostileFrames(); i++ {
					fmt.Fprintf(&sb, `<iframe src="http://h%d.x.test%s/x"></iframe>`, i, port)
				}
				w.Write([]byte(sb.String()))
				return
			}
			challengeOf(w, "basic", "r"+r.Host)
		}))
		defer srv.Close()
		b := startChromium(t, "about:blank", "--host-resolver-rules=MAP *.x.test 127.0.0.1")
		if os.Getenv("RELAIS_CHROMIUM_HOSTILE_NOFETCH") != "" {
			ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
			b.c.call(ctx, b.front().session, "Fetch.disable", nil, nil)
			cancel()
			t.Log("baseline: Fetch disabled")
		}
		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		open(b, "http://m.x.test"+strings.TrimPrefix(srv.URL, "http://127.0.0.1")+"/dos")
		time.Sleep(3 * time.Second)
		for _, d := range []time.Duration{2, 6, 12} {
			time.Sleep(d * time.Second)
			start := time.Now()
			_ = b.state()
			v := evaluate(t, b, "document.querySelectorAll('iframe').length+''")
			mu.Lock()
			h := hits
			mu.Unlock()
			t.Logf("+%vs: iframes %s, server hits %d, eval+state %v, state %+v", d, v, h, time.Since(start), b.state())
			if time.Since(start) > 3*time.Second {
				t.Errorf("relais-screen slow to answer")
			}
		}
		time.Sleep(10 * time.Second)
		runtime.GC()
		runtime.ReadMemStats(&m1)
		var sb strings.Builder
		pprof.Lookup("goroutine").WriteTo(&sb, 1)
		n := 0
		for _, g := range strings.Split(sb.String(), "\n\n") {
			if strings.Contains(g, "internal/screenhost.(*browser)") || strings.Contains(g, "screenhost.(*cdp).call") {
				n++
				t.Logf("relais-screen goroutines:\n%.600s", g)
			}
		}
		t.Logf("after the waits: %d groups of relais-screen goroutines, heap %d KiB -> %d KiB, state %+v", n, m0.HeapAlloc>>10, m1.HeapAlloc>>10, b.state())
		{
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			var r map[string]any
			err := b.c.call(ctx, b.front().session, "Page.navigate", map[string]any{"url": plain.URL + "/diag"}, &r)
			cancel()
			t.Logf("Page.navigate: %v %v", r, err)
			t0 := time.Now()
			for ; time.Since(t0) < 100*time.Second; time.Sleep(2 * time.Second) {
				if v := evaluate(t, b, "location.href+' '+document.readyState"); strings.Contains(v, "/diag") {
					break
				}
			}
			t.Logf("after navigate (%v later): %s", time.Since(t0), evaluate(t, b, "location.href+' '+document.readyState"))
			b.mu.Lock()
			pg := b.front()
			t.Logf("pg.auth %+v", pg.auth)
			b.mu.Unlock()
		}
		// Still usable?
		start := time.Now()
		open(b, plain.URL+"/after")
		chromiumUntil(t, b, "plain after", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/after") && !s.Loading })
		t.Logf("navigated away in %v", time.Since(start))
	})
	if strings.Contains(logs.String(), chromiumPassword) {
		t.Errorf("password in the log: %s", logs)
	}
}

func hostileFrames() int {
	n := 300
	if v := os.Getenv("RELAIS_CHROMIUM_HOSTILE_FRAMES"); v != "" {
		fmt.Sscan(v, &n)
	}
	return n
}
