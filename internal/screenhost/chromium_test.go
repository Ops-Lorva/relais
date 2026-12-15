package screenhost

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// TestChromiumHTTPAuth drives a real Chromium (RELAIS_CHROMIUM: its path;
// skipped without) on a server that asks for Basic authentication, opened
// after relais-screen follows the page or at the browser's start (the
// challenge met before): the page's state names the challenge, the
// credential sent for its origin opens the page, the server sees it.
func TestChromiumHTTPAuth(t *testing.T) {
	for _, start := range []bool{false, true} {
		t.Run(map[bool]string{false: "navigated", true: "at start"}[start], func(t *testing.T) { chromiumHTTPAuth(t, start) })
	}
}

func chromiumHTTPAuth(t *testing.T, atStart bool) {
	path := os.Getenv("RELAIS_CHROMIUM")
	if path == "" {
		t.Skip("RELAIS_CHROMIUM not set")
	}
	var authorized atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); ok && u == "admin" && p == "secret" {
			authorized.Add(1)
			w.Write([]byte("<h1>welcome</h1>"))
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="Transmission"`)
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte("<h1>refused</h1>"))
	}))
	defer srv.Close()
	toR, toW, _ := os.Pipe()
	fromR, fromW, _ := os.Pipe()
	address := srv.URL + "/transmission/web/"
	first := "about:blank"
	if atStart {
		first = address
	}
	cmd := exec.Command(path, "--headless=new", "--remote-debugging-pipe", "--user-data-dir="+t.TempDir(),
		"--no-first-run", "--disable-gpu", "--disable-dev-shm-usage", first)
	cmd.ExtraFiles = []*os.File{toR, fromW}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	toR.Close()
	fromW.Close()
	b := newBrowser(newCDP(toW, fromR))
	defer func() {
		b.close()
		cmd.Process.Kill()
		cmd.Wait()
	}()
	until := func(what string, ok func() bool) {
		t.Helper()
		for limit := time.Now().Add(90 * time.Second); !ok(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(limit) {
				t.Fatalf("%s: %+v", what, b.state())
			}
		}
	}
	if !atStart {
		until("no page", func() bool { return b.state().URL == "about:blank" })
		// Fetch is enabled right after the page is followed.
		time.Sleep(time.Second)
		b.apply(screenproto.Command{Op: screenproto.OpNavigate, URL: address})
	}
	until("challenge", func() bool { return b.state().Auth == srv.URL })
	if s := b.state(); s.Realm != "Transmission" || authorized.Load() != 0 {
		t.Fatalf("%+v, %d", s, authorized.Load())
	}
	if got := b.apply(screenproto.Command{Op: screenproto.OpAuth, Origin: "http://192.0.2.1", User: "admin", Password: "secret"}); got != screenproto.FillOrigin {
		t.Fatalf("other origin: %s", got)
	}
	if got := b.apply(screenproto.Command{Op: screenproto.OpAuth, Origin: srv.URL, User: "admin", Password: "secret"}); got != screenproto.FillDone {
		t.Fatalf("auth: %s", got)
	}
	until("page opened", func() bool { s := b.state(); return s.Auth == "" && s.URL == address })
	pg := b.front()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var r struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := b.c.call(ctx, pg.session, "Runtime.evaluate", map[string]any{"expression": "document.body.innerText", "returnByValue": true}, &r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Result.Value, "welcome") || authorized.Load() == 0 {
		raw, _ := json.Marshal(r)
		t.Fatalf("page %s, authorized %d", raw, authorized.Load())
	}
}
