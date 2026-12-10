package sources

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// clientArchive sets the authentication header of an archive source
// towards its only host: a redirect elsewhere does not receive it.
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

// archiveHTTP downloads the archive of an "archive" source. If the server
// answers 304 to If-None-Match, or returns the same ETag as the known
// revision, inchange is true and corps is nil. Otherwise, etag is the
// returned ETag (empty if there is none: the revision will then be the
// archive's SHA-256).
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
