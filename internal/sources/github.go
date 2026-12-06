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

// API GitHub et hôtes qui reçoivent le jeton d'une source GitHub.
// Variables pour les tests (faux GitHub local).
var (
	apiGitHub   = "https://api.github.com"
	hotesGitHub = []string{"api.github.com", "codeload.github.com"}
)

// racinesTLS remplace les autorités du système ; nil en production.
var racinesTLS *x509.CertPool

// delai borne chaque requête vers une source, téléchargement compris.
const delai = 60 * time.Second

// nouveauClient rend un client HTTPS sans proxy implicite, qui suit au plus
// 5 redirections, toutes en HTTPS. entete pose l'en-tête d'authentification
// sur une requête : appelé à chaque saut, il décide selon l'hôte.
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

// demander envoie une requête GET et rend la réponse ; un code autre que
// 200 (ou 304 si accepte304) est une erreur. L'erreur ne contient jamais le
// secret : seulement l'URL, sans paramètres, et le code.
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
		// Le premier saut passe par la même règle que les suivants.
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

// erreurReponse est une réponse HTTP d'un code inattendu.
type erreurReponse struct {
	adresse, statut string
	code            int
}

func (e *erreurReponse) Error() string { return e.adresse + " : réponse " + e.statut }

// sansRequete retire la requête et le fragment d'une URL, qui peuvent
// porter un jeton.
func sansRequete(adresse string) string {
	u, err := url.Parse(adresse)
	if err != nil {
		return "?"
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return u.String()
}

// clientGitHub pose « Authorization: Bearer <jeton> » vers les seuls hôtes
// de GitHub, et le retire ailleurs.
func clientGitHub(jeton string) *http.Client {
	return nouveauClient(func(r *http.Request) {
		r.Header.Del("Authorization")
		if jeton != "" && slices.Contains(hotesGitHub, r.URL.Host) {
			r.Header.Set("Authorization", "Bearer "+jeton)
		}
	})
}

// adresseGitHub rend l'adresse de l'API pour le dépôt et la ressource.
func adresseGitHub(depot, ressource, ref string) string {
	proprietaire, nom, _ := strings.Cut(depot, "/")
	return apiGitHub + "/repos/" + url.PathEscape(proprietaire) + "/" + url.PathEscape(nom) + "/" + ressource + "/" + echapperRef(ref)
}

// echapperRef échappe chaque segment d'une branche (feature/x).
func echapperRef(ref string) string {
	parties := strings.Split(ref, "/")
	for i, p := range parties {
		parties[i] = url.PathEscape(p)
	}
	return strings.Join(parties, "/")
}

// errDepotVide signale un dépôt GitHub sans commit : GitHub répond 409
// Conflict (« Git Repository is empty. ») sur commits/{ref}.
var errDepotVide = errors.New("dépôt vide")

// errRevisionGitHub : GitHub a répondu sans SHA lisible.
var errRevisionGitHub = errors.New("révision GitHub illisible")

// revisionGitHub rend le SHA du dernier commit de la branche, errDepotVide
// si le dépôt n'a aucun commit.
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

// archiveGitHub ouvre l'archive tar.gz du dépôt à la révision rev.
func archiveGitHub(ctx context.Context, s Source, jeton, rev string) (io.ReadCloser, error) {
	resp, err := demander(ctx, clientGitHub(jeton), adresseGitHub(s.Depot, "tarball", rev),
		map[string]string{"X-GitHub-Api-Version": "2022-11-28"}, false)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}
