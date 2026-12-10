package sources

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// GitHub API and hosts that receive a GitHub source's token. Variables for
// the tests (local fake GitHub).
var (
	apiGitHub   = "https://api.github.com"
	hotesGitHub = []string{"api.github.com", "codeload.github.com"}
)

// racinesTLS replaces the system's authorities; nil in production.
var racinesTLS *x509.CertPool

// delai bounds each request to a source, download included.
const delai = 60 * time.Second

// nouveauClient returns an HTTPS client without an implicit proxy, which
// follows at most 5 redirects, all in HTTPS. entete sets the
// authentication header on a request: called at each hop, it decides
// according to the host.
func nouveauClient(entete func(r *http.Request)) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{RootCAs: racinesTLS, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   delai,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("trop de redirections")
			}
			if r.URL.Scheme != "https" {
				return errors.New("redirection hors HTTPS refusée")
			}
			entete(r)
			return nil
		},
	}
}

// demander sends a GET request and returns the response; a code other
// than 200 (or 304 if accepte304) is an error. The error never contains
// the secret: only the URL, without parameters, and the code.
func demander(ctx context.Context, c *http.Client, adresse string, entetes map[string]string, accepte304 bool) (*http.Response, error) {
	u, err := url.Parse(adresse)
	if err != nil || u.Scheme != "https" {
		return nil, errors.New("adresse HTTPS attendue")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, adresse, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "relais-hub")
	for k, v := range entetes {
		r.Header.Set(k, v)
	}
	if c.CheckRedirect != nil {
		// The first hop goes through the same rule as the following ones.
		if err := c.CheckRedirect(r, nil); err != nil {
			return nil, err
		}
	}
	resp, err := c.Do(r)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("%s : %v", sansRequete(adresse), err)
	}
	if resp.StatusCode == http.StatusOK || (accepte304 && resp.StatusCode == http.StatusNotModified) {
		return resp, nil
	}
	resp.Body.Close()
	return nil, &erreurReponse{adresse: sansRequete(resp.Request.URL.String()), statut: resp.Status, code: resp.StatusCode}
}

// erreurReponse is an HTTP response with an unexpected code.
type erreurReponse struct {
	adresse, statut string
	code            int
}

func (e *erreurReponse) Error() string { return e.adresse + " : réponse " + e.statut }

// sansRequete removes the query and the fragment of a URL, which can
// carry a token.
func sansRequete(adresse string) string {
	u, err := url.Parse(adresse)
	if err != nil {
		return "?"
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return u.String()
}

// clientGitHub sets "Authorization: Bearer <jeton>" towards GitHub's hosts
// only, and removes it elsewhere.
func clientGitHub(jeton string) *http.Client {
	return nouveauClient(func(r *http.Request) {
		r.Header.Del("Authorization")
		if jeton != "" && slices.Contains(hotesGitHub, r.URL.Host) {
			r.Header.Set("Authorization", "Bearer "+jeton)
		}
	})
}

// adresseGitHub returns the API address for the repository and the
// resource.
func adresseGitHub(depot, ressource, ref string) string {
	proprietaire, nom, _ := strings.Cut(depot, "/")
	return apiGitHub + "/repos/" + url.PathEscape(proprietaire) + "/" + url.PathEscape(nom) + "/" + ressource + "/" + echapperRef(ref)
}

// echapperRef escapes each segment of a branch (feature/x).
func echapperRef(ref string) string {
	parties := strings.Split(ref, "/")
	for i, p := range parties {
		parties[i] = url.PathEscape(p)
	}
	return strings.Join(parties, "/")
}

// errDepotVide signals a GitHub repository without a commit: GitHub
// answers 409 Conflict ("Git Repository is empty.") on commits/{ref}.
var errDepotVide = errors.New("dépôt vide")

// errRevisionGitHub: GitHub answered without a readable SHA.
var errRevisionGitHub = errors.New("révision GitHub illisible")

// revisionGitHub returns the SHA of the branch's last commit, errDepotVide
// if the repository has no commit.
func revisionGitHub(ctx context.Context, s Source, jeton string) (string, error) {
	resp, err := demander(ctx, clientGitHub(jeton), adresseGitHub(s.Depot, "commits", s.Ref),
		map[string]string{"Accept": "application/vnd.github.sha", "X-GitHub-Api-Version": "2022-11-28"}, false)
	var er *erreurReponse
	if errors.As(err, &er) && er.code == http.StatusConflict {
		return "", errDepotVide
	}
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", err
	}
	rev := strings.TrimSpace(string(b))
	if rev == "" || strings.ContainsFunc(rev, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	}) {
		return "", errRevisionGitHub
	}
	return rev, nil
}

// archiveGitHub opens the repository's tar.gz archive at revision rev.
func archiveGitHub(ctx context.Context, s Source, jeton, rev string) (io.ReadCloser, error) {
	resp, err := demander(ctx, clientGitHub(jeton), adresseGitHub(s.Depot, "tarball", rev),
		map[string]string{"X-GitHub-Api-Version": "2022-11-28"}, false)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}
