// Package rangement porte les règles communes aux éléments des sources
// (bibliothèque de scripts et de configurations), partagées par les
// paquets sources, scripts et bibliotheque sans cycle d'imports.
package rangement

import (
	"path"
	"strings"
)

// Dossier rend le dossier d'affichage d'un élément d'après son chemin :
// son dossier parent (le slug final est retiré), sans les segments
// techniques scripts et configs, où qu'ils soient. Ainsi
// cisco/scripts/ios/base-config et l'ancien scripts/cisco/ios/base-config
// rendent tous deux cisco/ios.
func Dossier(chemin string) string {
	var garde []string
	for _, s := range strings.Split(path.Dir(chemin), "/") {
		if s != "scripts" && s != "configs" && s != "." && s != "" {
			garde = append(garde, s)
		}
	}
	return strings.Join(garde, "/")
}
