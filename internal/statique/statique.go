// Package statique porte les fichiers statiques communs au hub et à la
// page web locale du boîtier : feuille de style, scripts, polices,
// xterm.js. Il n'importe rien du projet, pour que l'agent l'embarque sans
// rien du hub.
package statique

import (
	"embed"
	"io/fs"
	"net/http"
)

// FS contient le dossier static/.
//
//go:embed static
var FS embed.FS

// Handler sert les fichiers statiques ; à monter sur "/static/" sans
// retirer le préfixe (le chemin /static/x correspond au fichier static/x).
// Un dossier répond 404 : pas de liste des fichiers.
func Handler() http.Handler {
	return http.FileServerFS(sansDossiers{FS})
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
