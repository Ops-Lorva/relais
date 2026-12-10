package majagent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/depotapt"
)

// Public repository of the agent's Releases, read without a token.
// Variables for the tests (fake local GitHub).
var (
	apiGitHub    = "https://api.github.com"
	clientGitHub = nouveauClient()
)

const depotPublic = "Ops-Lorva/relais"

// tailleMaxListe bounds the API's response.
const tailleMaxListe = 4 << 20

// nouveauClient returns an HTTPS client without implicit proxy or token,
// which follows at most 5 redirects, all over HTTPS (the attached files go
// through a GitHub storage host).
func nouveauClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			ForceAttemptHTTP2:     true,
		},
		Timeout: 5 * time.Minute,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("trop de redirections")
			}
			if r.URL.Scheme != "https" {
				return errors.New("redirection hors HTTPS refusée")
			}
			return nil
		},
	}
}

// Release is an agent-* Release of the public repository. Debs: package
// URL per architecture.
type Release struct {
	Version    string
	Preversion bool
	Publiee    int64
	Debs       map[string]string
}

// Archs returns the Release's architectures, sorted.
func (r Release) Archs() []string {
	var l []string
	for a := range r.Debs {
		l = append(l, a)
	}
	slices.Sort(l)
	return l
}

// lire sends a GET and returns at most max bytes of the body; a code
// other than 200 is an error.
func lire(ctx context.Context, adresse string, max int64) ([]byte, error) {
	u, err := url.Parse(adresse)
	if err != nil || u.Scheme != "https" {
		return nil, fmt.Errorf("%w : adresse HTTPS attendue", ErrGitHub)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, adresse, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "relais-hub")
	resp, err := clientGitHub.Do(r)
	if err != nil {
		return nil, fmt.Errorf("%w : %v", ErrGitHub, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w : %s : %s", ErrGitHub, u.Path, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, fmt.Errorf("%w : %v", ErrGitHub, err)
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w : %s : plus de %d octets", ErrGitHub, u.Path, max)
	}
	return b, nil
}

// Releases returns the published agent-* Releases (neither draft nor
// other prefix) of the public repository, the most recent first.
func Releases(ctx context.Context) ([]Release, error) {
	b, err := lire(ctx, apiGitHub+"/repos/"+depotPublic+"/releases?per_page=50", tailleMaxListe)
	if err != nil {
		return nil, err
	}
	var brutes []struct {
		Tag        string    `json:"tag_name"`
		Draft      bool      `json:"draft"`
		Prerelease bool      `json:"prerelease"`
		Publiee    time.Time `json:"published_at"`
		Assets     []struct {
			Nom string `json:"name"`
			URL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &brutes); err != nil {
		return nil, fmt.Errorf("%w : réponse illisible", ErrGitHub)
	}
	var l []Release
	for _, x := range brutes {
		v, ok := strings.CutPrefix(x.Tag, "agent-")
		if !ok || x.Draft || !motifVersion.MatchString(v) {
			continue
		}
		r := Release{Version: v, Preversion: x.Prerelease, Publiee: x.Publiee.Unix(), Debs: map[string]string{}}
		for _, a := range x.Assets {
			if version, arch, err := lireNom(a.Nom); err == nil && version == v {
				r.Debs[arch] = a.URL
			}
		}
		l = append(l, r)
	}
	slices.SortStableFunc(l, func(a, b Release) int { return comparerVersions(b.Version, a.Version) })
	return l, nil
}

// depot returns the APT repository whose signed index authenticates the
// retrieved packages: the configuration's, otherwise the official one,
// with its key.
func depot(d *app.Deps) (depotapt.Depot, error) {
	dp := depotapt.Depot{URL: depotapt.URLOfficielle, Lire: lire}
	if d.Cfg.DepotAgent != "" {
		dp.URL = d.Cfg.DepotAgent
	}
	cle := depotapt.CleOfficielle
	if len(d.Cfg.ClesDepotAgent) > 0 {
		cle = d.Cfg.ClesDepotAgent
	}
	var err error
	dp.Cles, err = depotapt.Cles(cle)
	return dp, err
}

// importerRelease downloads the packages of the agent-<version> Release,
// authenticates them through the APT repository's signed index (the
// Release's SHA256SUMS, unsigned, is not read) and keeps them, encrypted.
// All or nothing: a package absent from the index or different keeps no
// package (ErrSommes).
func importerRelease(ctx context.Context, d *app.Deps, u *app.Utilisateur, version string) ([]Paquet, error) {
	l, err := Releases(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(r Release) bool { return r.Version == version })
	if i < 0 || len(l[i].Debs) == 0 {
		return nil, ErrIntrouvable
	}
	r := l[i]
	dp, err := depot(d)
	if err != nil {
		return nil, err
	}
	debs := map[string][]byte{}
	for _, arch := range r.Archs() {
		nom := "relais-agent_" + version + "_" + arch + ".deb"
		e, err := dp.Paquet(ctx, "relais-agent", version, arch)
		if errors.Is(err, depotapt.ErrIndex) || errors.Is(err, depotapt.ErrAbsent) {
			return nil, fmt.Errorf("%w : %s : %v", ErrSommes, nom, err)
		} else if err != nil {
			return nil, err
		}
		deb, err := lire(ctx, r.Debs[arch], tailleMaxPaquet)
		if err != nil {
			return nil, err
		}
		if err := e.Verifier(deb); err != nil {
			return nil, fmt.Errorf("%w : %v", ErrSommes, err)
		}
		debs[arch] = deb
	}
	var avant int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM majs_agent WHERE version = ?`, version).Scan(&avant); err != nil {
		return nil, err
	}
	var ps []Paquet
	for _, arch := range r.Archs() {
		p, err := ajouterPaquet(ctx, d, u, version, arch, OrigineGitHub, debs[arch])
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	if avant < len(ps) {
		journaliser(ctx, d, u, nil, "majagent.audit.fetched", version)
	}
	return ps, nil
}

// releasesEnCache returns the list of Releases, reread at most every 15
// min (10 s at most for the page); the error of the last read is returned
// with the previous list.
func (s *service) releasesEnCache(ctx context.Context) ([]Release, error) {
	s.cache.Lock()
	defer s.cache.Unlock()
	if !s.cache.le.IsZero() && s.maintenant().Sub(s.cache.le) < 15*time.Minute {
		return s.cache.releases, s.cache.err
	}
	ctx, annuler := context.WithTimeout(ctx, 10*time.Second)
	defer annuler()
	l, err := Releases(ctx)
	s.cache.le, s.cache.err = s.maintenant(), err
	if err == nil {
		s.cache.releases = l
	} else {
		logf("Releases : %v", err)
	}
	return s.cache.releases, err
}
