package sources

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// clientArchive pose l'en-tête d'authentification d'une source archive
// vers son seul hôte : une redirection ailleurs ne le reçoit pas.
func clientArchive(s Source, secret string) *http.Client {
	hote := ""
	if u, err := url.Parse(s.URL); err == nil {
		hote = u.Host
	}
	return nouveauClient(func(r *http.Request) {
		if s.EnteteNom == "" {
			return
		}
		r.Header.Del(s.EnteteNom)
		if secret != "" && r.URL.Host == hote {
			r.Header.Set(s.EnteteNom, secret)
		}
	})
}

// archiveHTTP télécharge l'archive d'une source « archive ». Si le serveur
// répond 304 à If-None-Match, ou rend le même ETag que la révision connue,
// inchange est vrai et corps est nil. Sinon, etag est l'ETag rendu (vide
// s'il n'y en a pas : la révision sera alors le SHA-256 de l'archive).
func archiveHTTP(ctx context.Context, s Source, secret string) (corps io.ReadCloser, etag string, inchange bool, err error) {
	entetes := map[string]string{}
	if strings.HasPrefix(s.Revision, `"`) || strings.HasPrefix(s.Revision, `W/"`) {
		entetes["If-None-Match"] = s.Revision
	}
	resp, err := demander(ctx, clientArchive(s, secret), s.URL, entetes, true)
	if err != nil {
		return nil, "", false, err
	}
	etag = resp.Header.Get("ETag")
	if resp.StatusCode == http.StatusNotModified || (etag != "" && etag == s.Revision) {
		resp.Body.Close()
		return nil, etag, true, nil
	}
	return resp.Body, etag, false, nil
}
