package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// reAnciennes reconnaît les adresses GET de la 0.6 qui ne répondent plus qu'en
// 301 (carte des adresses du plan 0.7) : aucun lien, message ou
// redirection du hub ne doit encore y mener. Les POST gardent leur chemin.
var reAnciennes = regexp.MustCompile(`(?:href="|return "|Redirect\(w, r, "|"lien": ")` +
	`(/settings(?:/agent|/signing|/storage)?|/users|/profile(?:/security|/notifications)?|/equipment|/configs|/credentials(?:/new)?)(?:["?#])` +
	`|(?:href="|Redirect\(w, r, ")[^"]*\?tab=|href="/library\?site=|href="/devices/[^"]*/(?:shell|profiles)"|"\?tab=`)

// TestAucuneAncienneAdresse : gabarits et code du hub ne citent plus une
// ancienne adresse comme lien.
func TestAucuneAncienneAdresse(t *testing.T) {
	racine := filepath.Join("..")
	err := filepath.WalkDir(racine, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && strings.HasPrefix(e.Name(), "_") {
			return filepath.SkipDir
		}
		if e.IsDir() || strings.HasSuffix(p, "_test.go") || !(strings.HasSuffix(p, ".go") || strings.HasSuffix(p, ".html")) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, l := range strings.Split(string(b), "\n") {
			if m := reAnciennes.FindString(l); m != "" {
				t.Errorf("%s:%d : ancienne adresse %q", p, i+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
