// Package rangement carries the rules common to the elements of the
// sources (library of scripts and configurations), shared by the
// sources, scripts and bibliotheque packages without an import cycle.
package rangement

import (
	"path"
	"strings"
)

// Dossier returns an element's display folder from its path: its parent
// folder (the final slug is removed), without the technical segments
// scripts and configs, wherever they are. Thus
// cisco/scripts/ios/base-config and the old scripts/cisco/ios/base-config
// both return cisco/ios.
func Dossier(chemin string) string {
	var garde []string
	for _, s := range strings.Split(path.Dir(chemin), "/") {
		if s != "scripts" && s != "configs" && s != "." && s != "" {
			garde = append(garde, s)
		}
	}
	return strings.Join(garde, "/")
}
