package docsite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Bounds of the web bookmarks of a site.
const (
	MaxWebBookmarks    = 200
	maxWebBookmarkName = 100
)

// WebBookmark is an address the Web tab of the site's boxes offers: a
// bookmark of the site (ID not zero), or the address of a device sheet
// (WebSuggestions, ID zero, never stored). URL: canonical form of
// agentproto.CibleWeb.
type WebBookmark struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// WebBookmarks returns the bookmarks of site siteID, by name.
func WebBookmarks(ctx context.Context, d *app.Deps, siteID int64) ([]WebBookmark, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, name, url FROM site_web_bookmarks WHERE site_id = ? AND retired_at IS NULL
		ORDER BY name COLLATE NOCASE, id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []WebBookmark
	for rows.Next() {
		var b WebBookmark
		if err := rows.Scan(&b.ID, &b.Name, &b.URL); err != nil {
			return nil, err
		}
		l = append(l, b)
	}
	return l, rows.Err()
}

// WebSuggestions returns the web addresses of the device sheets of site
// siteID: primary address and interfaces, each once, as the tab opens
// them (http), named after the device (and the interface).
func WebSuggestions(ctx context.Context, d *app.Deps, siteID int64) ([]WebBookmark, error) {
	l, err := Equipements(ctx, d, siteID)
	if err != nil {
		return nil, err
	}
	var out []WebBookmark
	seen := map[string]bool{}
	add := func(name, address string) {
		c, ok := agentproto.CibleWeb(address)
		if !ok || seen[c] {
			return
		}
		seen[c] = true
		out = append(out, WebBookmark{Name: name, URL: c})
	}
	for _, e := range l {
		add(e.Nom, e.Adresse)
		for _, i := range e.Interfaces {
			add(e.Nom+" · "+i.Nom, i.Adresse)
		}
	}
	return out, nil
}

// webBookmarkName returns the name of a bookmark: the one entered, else
// its address without the scheme.
func webBookmarkName(name, address string) (string, error) {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) {
		return "", ErrSaisie{"sitedoc.bookmark.error.name_utf8"}
	}
	// Control characters, line and paragraph separators, and the
	// invisible format characters: zero widths, bidirectional marks, BOM,
	// soft hyphen.
	if strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) {
		return "", ErrSaisie{"sitedoc.bookmark.error.name_chars"}
	}
	if utf8.RuneCountInString(name) > maxWebBookmarkName {
		return "", ErrSaisie{"sitedoc.bookmark.error.name"}
	}
	if name != "" {
		return name, nil
	}
	u, err := url.Parse(address)
	if err != nil {
		return address, nil
	}
	if u.Path == "/" && u.RawQuery == "" {
		return u.Host, nil
	}
	return strings.TrimPrefix(address, u.Scheme+"://"), nil
}

// addWebBookmark records a bookmark of site s.
func addWebBookmark(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, name, address string) (WebBookmark, error) {
	c, ok := agentproto.CibleWeb(address)
	if !ok {
		return WebBookmark{}, ErrSaisie{"sitedoc.bookmark.error.url"}
	}
	name, err := webBookmarkName(name, c)
	if err != nil {
		return WebBookmark{}, err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return WebBookmark{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM site_web_bookmarks WHERE site_id = ? AND retired_at IS NULL`, s.ID).Scan(&n); err != nil {
		return WebBookmark{}, err
	}
	if n >= MaxWebBookmarks {
		return WebBookmark{}, ErrSaisie{"sitedoc.bookmark.error.limit"}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO site_web_bookmarks (site_id, name, url, created_by, created_at) VALUES (?, ?, ?, ?, ?)`,
		s.ID, name, c, u.ID, time.Now().Unix())
	if err != nil {
		return WebBookmark{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return WebBookmark{}, err
	}
	if err := tx.Commit(); err != nil {
		return WebBookmark{}, err
	}
	noter(ctx, d, u, "journal.site_web_bookmark_added", name, s, c)
	return WebBookmark{ID: id, Name: name, URL: c}, nil
}

// retireWebBookmark removes bookmark id of site s (retired_at).
func retireWebBookmark(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, id int64) error {
	var b WebBookmark
	err := d.DB.QueryRowContext(ctx, `SELECT name, url FROM site_web_bookmarks WHERE id = ? AND site_id = ? AND retired_at IS NULL`, id, s.ID).Scan(&b.Name, &b.URL)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIntrouvable
	}
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_web_bookmarks SET retired_at = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_web_bookmark_retired", b.Name, s, b.URL)
	return nil
}

// webBookmarkAdd serves POST /sites/{id}/web-bookmarks (name, url),
// from the Web tab: the bookmark in JSON, 400 {"error": message} for a
// refused input.
func webBookmarkAdd(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	b, err := addWebBookmark(r.Context(), d, app.UtilisateurDe(r.Context()), s, r.PostFormValue("name"), r.PostFormValue("url"))
	var saisie ErrSaisie
	if err != nil && !errors.As(err, &saisie) {
		erreurInterne(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": i18n.TC(r.Context(), saisie.Cle)})
		return
	}
	json.NewEncoder(w).Encode(b)
}

// webBookmarkRetire serves POST /sites/{id}/web-bookmarks/{oid}/retire.
func webBookmarkRetire(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("oid"), 10, 64)
	if err != nil {
		introuvable(w, r)
		return
	}
	if err := retireWebBookmark(r.Context(), d, app.UtilisateurDe(r.Context()), s, id); err != nil {
		echec(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte("{}"))
}
