package agent

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lancerHTTP serves f over HTTP on 127.0.0.1 and returns the base URL.
func lancerHTTP(t *testing.T, f *Fichiers) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, fin := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- ServirHTTPSur(ctx, l, f) }()
	t.Cleanup(func() {
		fin()
		if err := <-fini; err != nil {
			t.Errorf("servirHTTP : %v", err)
		}
	})
	return "http://" + l.Addr().String()
}

func requeteHTTP(t *testing.T, methode, url string, entetes map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(methode, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range entetes {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestHTTPRange(t *testing.T) {
	f, _ := fichiersVides(t)
	contenu := contenuTest(100_000)
	cacheDirect(t, f, "c9200.bin", contenu, time.Now().Add(time.Hour))
	base := lancerHTTP(t, f)

	res, corps := requeteHTTP(t, http.MethodGet, base+"/c9200.bin", nil)
	if res.StatusCode != http.StatusOK || corps != string(contenu) || res.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("GET : %d, %d octets, %q", res.StatusCode, len(corps), res.Header.Get("Content-Type"))
	}
	res, corps = requeteHTTP(t, http.MethodGet, base+"/c9200.bin", map[string]string{"Range": "bytes=1000-1999"})
	if res.StatusCode != http.StatusPartialContent || corps != string(contenu[1000:2000]) {
		t.Fatalf("Range : %d, %d octets", res.StatusCode, len(corps))
	}
	res, corps = requeteHTTP(t, http.MethodHead, base+"/c9200.bin", nil)
	if res.StatusCode != http.StatusOK || corps != "" || res.ContentLength != int64(len(contenu)) {
		t.Fatalf("HEAD : %d, %d", res.StatusCode, res.ContentLength)
	}
	for _, m := range []string{http.MethodPut, http.MethodPost, http.MethodDelete} {
		if res, _ := requeteHTTP(t, m, base+"/c9200.bin", nil); res.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s : %d", m, res.StatusCode)
		}
	}
}

func TestHTTPPasDeListing(t *testing.T) {
	f, dir := fichiersVides(t)
	cacheDirect(t, f, "c9200.bin", []byte("image"), time.Now().Add(time.Hour))
	os.WriteFile(filepath.Join(dir, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600)
	base := lancerHTTP(t, f)
	for _, chemin := range []string{"/", "/fichiers/", "/depots/", "/../agent.json", "/%2e%2e/agent.json", "/..%2fagent.json", "/a%00b", "/fichiers/c9200.bin", "/c9200.bin/", "/x/c9200.bin"} {
		res, corps := requeteHTTP(t, http.MethodGet, base+chemin, nil)
		if res.StatusCode != http.StatusNotFound || strings.Contains(corps, "c9200") || strings.Contains(corps, "secret") {
			t.Fatalf("%s : %d %q", chemin, res.StatusCode, corps)
		}
	}
}

func TestHTTPHorsFenetre(t *testing.T) {
	f, _ := fichiersVides(t)
	cacheDirect(t, f, "c9200.bin", []byte("image"), time.Now().Add(-time.Second))
	base := lancerHTTP(t, f)
	if res, _ := requeteHTTP(t, http.MethodGet, base+"/c9200.bin", nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("hors fenêtre : %d", res.StatusCode)
	}
	if res, _ := requeteHTTP(t, http.MethodHead, base+"/c9200.bin", nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("HEAD hors fenêtre : %d", res.StatusCode)
	}
}

func TestHTTPPasSurLeTunnel(t *testing.T) {
	f, _ := fichiersVides(t)
	cacheDirect(t, f, "c9200.bin", []byte("image"), time.Now().Add(time.Hour))
	avant := connexionParLeTunnel
	t.Cleanup(func() { connexionParLeTunnel = avant })
	connexionParLeTunnel = func(net.Conn) bool { return true }
	base := lancerHTTP(t, f)
	if _, err := http.Get(base + "/c9200.bin"); err == nil {
		t.Fatal("connexion par le tunnel servie")
	}
}
