// Package statique porte les fichiers statiques communs au hub et à la
// page web locale du boîtier : feuille de style, scripts, polices,
// xterm.js. Il n'importe rien du projet, pour que l'agent l'embarque sans
// rien du hub.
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

// FS contient le dossier static/.
//
//go:embed static
var FS embed.FS

// prefixeVersion précède l'empreinte dans une adresse versionnée :
// /static/v/<empreinte>/relais.css sert static/relais.css.
const prefixeVersion = "/static/v/"

// cacheImmuable : une adresse versionnée ne change jamais de contenu.
const cacheImmuable = "public, max-age=31536000, immutable"

var version, etags = empreintes()

// empreintes rend l'empreinte de l'ensemble des fichiers statiques (12
// caractères hexadécimaux) et l'ETag de chacun.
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

// Version rend l'empreinte des fichiers statiques : elle change dès qu'un
// fichier change, donc à chaque mise à jour qui touche l'un d'eux.
func Version() string { return version }

// Adresse rend l'adresse versionnée de static/<fichier>, servie en cache
// long et immuable ; les url() relatives de la feuille (polices) en
// héritent.
func Adresse(fichier string) string { return prefixeVersion + version + "/" + fichier }

// Handler sert les fichiers statiques ; à monter sur "/static/" sans
// retirer le préfixe (le chemin /static/x correspond au fichier static/x).
// Un dossier répond 404 : pas de liste des fichiers. Une adresse
// versionnée à l'empreinte courante se garde un an ; toute autre se
// revalide à chaque usage (ETag), pour ne jamais garder un fichier
// d'avant une mise à jour.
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

// sansDossiers cache les dossiers d'un système de fichiers : Open les
// donne pour inexistants.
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
