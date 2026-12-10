// Package statique carries the static files common to the hub and the
// box's local web page: style sheet, scripts, fonts, xterm.js. It imports
// nothing from the project, so that the agent embeds it without anything
// from the hub.
package statique

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
)

// FS contains the static/ folder.
//
//go:embed static
var FS embed.FS

// prefixeVersion precedes the hash in a versioned address:
// /static/v/<empreinte>/relais.css serves static/relais.css.
const prefixeVersion = "/static/v/"

// cacheImmuable: a versioned address never changes content.
const cacheImmuable = "public, max-age=31536000, immutable"

var version, etags = empreintes()

// empreintes returns the hash of the whole set of static files (12
// hexadecimal characters) and the ETag of each.
func empreintes() (string, map[string]string) {
	tout := sha256.New()
	etags := map[string]string{}
	var noms []string
	fs.WalkDir(FS, "static", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			noms = append(noms, p)
		}
		return nil
	})
	sort.Strings(noms)
	for _, n := range noms {
		b, _ := FS.ReadFile(n)
		h := sha256.Sum256(b)
		etags["/"+n] = `"` + hex.EncodeToString(h[:8]) + `"`
		tout.Write([]byte(n))
		tout.Write(h[:])
	}
	return hex.EncodeToString(tout.Sum(nil))[:12], etags
}

// Version returns the hash of the static files: it changes as soon as a
// file changes, hence at each update that touches one of them.
func Version() string { return version }

// Adresse returns the versioned address of static/<fichier>, served with a
// long and immutable cache; the relative url()s of the sheet (fonts)
// inherit it.
func Adresse(fichier string) string { return prefixeVersion + version + "/" + fichier }

// Handler serves the static files; to be mounted on "/static/" without
// stripping the prefix (the path /static/x matches the file static/x). A
// folder answers 404: no listing of the files. A versioned address at the
// current hash is kept for a year; any other is revalidated at each use
// (ETag), so as never to keep a file from before an update.
func Handler() http.Handler {
	fichiers := http.FileServerFS(sansDossiers{FS})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cache := "no-cache"
		if reste, ok := strings.CutPrefix(r.URL.Path, prefixeVersion); ok {
			empreinte, fichier, ok := strings.Cut(reste, "/")
			if !ok || fichier == "" || empreinte == "" {
				http.NotFound(w, r)
				return
			}
			if empreinte == version {
				cache = cacheImmuable
			}
			r2 := new(http.Request)
			*r2 = *r
			u := *r.URL
			u.Path, u.RawPath = "/static/"+fichier, ""
			r2.URL = &u
			r = r2
		}
		if etag, ok := etags[r.URL.Path]; ok {
			w.Header().Set("ETag", etag)
		}
		if path.Ext(r.URL.Path) == ".woff2" {
			w.Header().Set("Content-Type", "font/woff2")
		}
		w.Header().Set("Cache-Control", cache)
		fichiers.ServeHTTP(w, r)
	})
}

// sansDossiers hides the folders of a file system: Open reports them as
// nonexistent.
type sansDossiers struct{ fs.FS }

func (s sansDossiers) Open(nom string) (fs.File, error) {
	f, err := s.FS.Open(nom)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		f.Close()
		return nil, fs.ErrNotExist
	}
	return f, nil
}
