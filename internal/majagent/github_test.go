package majagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Ops-Lorva/relais/internal/depotapt"
)

// fauxGitHub serves the public repository's Releases API and the attached
// files, and the signed APT repository (/apt/) of the packages published
// at creation, over local HTTPS. sommes replaces SHA256SUMS; jetons
// records the Authorization headers received.
type fauxGitHub struct {
	srv    *httptest.Server
	debs   map[string][]byte // name → content
	apt    *depotapt.Faux
	sommes string
	mu     sync.Mutex
	jetons []string
	appels int
}

func nouveauGitHub(t *testing.T) *fauxGitHub {
	t.Helper()
	g := &fauxGitHub{debs: map[string][]byte{}, apt: depotapt.NouveauFaux(t)}
	for _, a := range []string{"amd64", "arm64", "armhf"} {
		g.debs["relais-agent_0.5.1_"+a+".deb"] = fauxDeb("0.5.1", a)
		g.apt.Ajouter("relais-agent", "0.5.1", a, g.debs["relais-agent_0.5.1_"+a+".deb"])
	}
	for nom, b := range g.debs {
		h := sha256.Sum256(b)
		g.sommes += hex.EncodeToString(h[:]) + "  " + nom + "\n"
	}
	g.sommes += "0000000000000000000000000000000000000000000000000000000000000000  relais-sign-linux-amd64\n"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/Ops-Lorva/relais/releases", func(w http.ResponseWriter, r *http.Request) {
		g.noter(r)
		base := "https://" + r.Host + "/dl/"
		var assets []map[string]any
		for nom := range g.debs {
			assets = append(assets, map[string]any{"name": nom, "browser_download_url": base + nom})
		}
		assets = append(assets, map[string]any{"name": "SHA256SUMS", "browser_download_url": base + "SHA256SUMS"})
		json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "hub-0.5.1", "published_at": "2026-12-03T10:00:00Z", "assets": []any{}},
			{"tag_name": "agent-0.6.0-rc.1", "prerelease": true, "published_at": "2026-12-04T09:00:00Z", "assets": []any{}},
			{"tag_name": "agent-0.7.0", "draft": true, "published_at": "2026-12-04T09:30:00Z", "assets": []any{}},
			{"tag_name": "agent-0.5.1", "published_at": "2026-12-02T10:00:00Z", "assets": assets},
			{"tag_name": "agent-0.5.0", "published_at": "2026-11-20T10:00:00Z", "assets": []any{}},
		})
	})
	mux.HandleFunc("GET /apt/", func(w http.ResponseWriter, r *http.Request) {
		g.noter(r)
		g.mu.Lock()
		b, ok := g.apt.Fichiers()[strings.TrimPrefix(r.URL.Path, "/apt/")]
		g.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	})
	mux.HandleFunc("GET /dl/{nom}", func(w http.ResponseWriter, r *http.Request) {
		g.noter(r)
		g.mu.Lock()
		defer g.mu.Unlock()
		if r.PathValue("nom") == "SHA256SUMS" {
			w.Write([]byte(g.sommes))
			return
		}
		b, ok := g.debs[r.PathValue("nom")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	})
	g.srv = httptest.NewTLSServer(mux)
	t.Cleanup(g.srv.Close)
	ancienneAPI, ancienClient := apiGitHub, clientGitHub
	apiGitHub, clientGitHub = g.srv.URL, g.srv.Client()
	t.Cleanup(func() { apiGitHub, clientGitHub = ancienneAPI, ancienClient })
	return g
}

// brancher gives b's hub the fake's APT repository and its key.
func (g *fauxGitHub) brancher(b *banc) {
	b.d.Cfg.DepotAgent = g.srv.URL + "/apt"
	b.d.Cfg.ClesDepotAgent = g.apt.Cle()
}

// sommesCoherentes redoes SHA256SUMS over the served packages.
func (g *fauxGitHub) sommesCoherentes() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sommes = ""
	for nom, b := range g.debs {
		h := sha256.Sum256(b)
		g.sommes += hex.EncodeToString(h[:]) + "  " + nom + "\n"
	}
}

func (g *fauxGitHub) noter(r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.appels++
	if a := r.Header.Get("Authorization"); a != "" {
		g.jetons = append(g.jetons, a)
	}
}

// TestVersionsGitHub: only the published agent-* Releases are offered,
// the most recent first, without a token; a retrieved version is checked
// by the APT repository's signed index and kept encrypted, one per
// architecture.
func TestVersionsGitHub(t *testing.T) {
	g := nouveauGitHub(t)
	b := nouveauBanc(t)
	g.brancher(b)
	ctx := context.Background()
	l, err := Releases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var versions []string
	for _, r := range l {
		versions = append(versions, r.Version)
	}
	if len(versions) != 3 || versions[0] != "0.6.0-rc.1" || versions[1] != "0.5.1" || versions[2] != "0.5.0" {
		t.Fatalf("versions : %v", versions)
	}
	if !l[0].Preversion || l[1].Preversion || len(l[1].Archs()) != 3 {
		t.Errorf("détail : %+v", l[:2])
	}
	ps, err := importerRelease(ctx, b.d, admin, "0.5.1")
	if err != nil || len(ps) != 3 {
		t.Fatalf("import : %d paquets, %v", len(ps), err)
	}
	for _, p := range ps {
		deb := g.debs["relais-agent_0.5.1_"+p.Arch+".deb"]
		h := sha256.Sum256(deb)
		if p.Version != "0.5.1" || p.SHA256 != hex.EncodeToString(h[:]) || p.Taille != int64(len(deb)) || p.Origine != OrigineGitHub {
			t.Errorf("paquet : %+v", p)
		}
		brut, err := os.ReadFile(filepath.Join(b.d.Cfg.Donnees, p.chemin))
		if err != nil || len(brut) == 0 || bytes.Contains(brut, deb) {
			t.Errorf("%s : paquet absent ou en clair sur disque (%v)", p.Arch, err)
		}
		clair, err := p.contenu(b.d)
		if err != nil || string(clair) != string(deb) {
			t.Errorf("%s : contenu relu faux (%v)", p.Arch, err)
		}
	}
	// Already there: nothing duplicated.
	if _, err := importerRelease(ctx, b.d, admin, "0.5.1"); err != nil {
		t.Errorf("second import : %v", err)
	}
	if n := b.compter(`SELECT COUNT(*) FROM majs_agent`); n != 3 {
		t.Errorf("%d paquets en base", n)
	}
	if _, err := importerRelease(ctx, b.d, admin, "9.9.9"); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("version inconnue : %v", err)
	}
	if len(g.jetons) > 0 || g.appels == 0 {
		t.Errorf("jetons envoyés à GitHub : %v (%d appels)", g.jetons, g.appels)
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'majagent.audit.fetched' AND detail = '0.5.1'`) != 1 {
		t.Error("récupération non journalisée")
	}
}

// TestPaquetNonAuthentifie: a package absent from the APT repository's
// signed index, or different, keeps nothing of the version, even with a
// consistent SHA256SUMS; an index signed by another key is refused.
func TestPaquetNonAuthentifie(t *testing.T) {
	ctx := context.Background()
	rien := func(b *banc) {
		t.Helper()
		if n := b.compter(`SELECT COUNT(*) FROM majs_agent`); n != 0 {
			t.Errorf("%d paquets gardés", n)
		}
	}
	t.Run("paquet altéré, SHA256SUMS cohérent", func(t *testing.T) {
		g := nouveauGitHub(t)
		b := nouveauBanc(t)
		g.brancher(b)
		g.debs["relais-agent_0.5.1_armhf.deb"] = append(fauxDeb("0.5.1", "armhf"), 'x')
		g.sommesCoherentes()
		if _, err := importerRelease(ctx, b.d, admin, "0.5.1"); !errors.Is(err, ErrSommes) {
			t.Fatalf("paquet altéré : %v", err)
		}
		rien(b)
	})
	t.Run("index signé par une autre clé", func(t *testing.T) {
		g := nouveauGitHub(t)
		b := nouveauBanc(t)
		g.brancher(b)
		b.d.Cfg.ClesDepotAgent = depotapt.NouveauFaux(t).Cle()
		if _, err := importerRelease(ctx, b.d, admin, "0.5.1"); !errors.Is(err, ErrSommes) {
			t.Fatalf("autre clé : %v", err)
		}
		rien(b)
	})
	t.Run("clé officielle par défaut", func(t *testing.T) {
		g := nouveauGitHub(t)
		b := nouveauBanc(t)
		g.brancher(b)
		b.d.Cfg.ClesDepotAgent = nil
		if _, err := importerRelease(ctx, b.d, admin, "0.5.1"); !errors.Is(err, ErrSommes) {
			t.Fatalf("clé officielle : %v", err)
		}
		rien(b)
	})
	t.Run("version absente du dépôt", func(t *testing.T) {
		g := nouveauGitHub(t)
		b := nouveauBanc(t)
		g.mu.Lock()
		g.apt = depotapt.NouveauFaux(t) // signed repository, without 0.5.1
		g.mu.Unlock()
		g.brancher(b)
		if _, err := importerRelease(ctx, b.d, admin, "0.5.1"); !errors.Is(err, ErrSommes) {
			t.Fatalf("version absente : %v", err)
		}
		rien(b)
	})
}
