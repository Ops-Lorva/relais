package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// reAnciennes recognises the 0.6 GET addresses that now only answer with a
// 301 (address map of the 0.7 plan): no link, message or redirect of the
// hub must lead there any more. POSTs keep their path.
var reAnciennes = regexp.MustCompile(`(?:href="|return "|Redirect\(w, r, "|"lien": ")` +
	`(/settings(?:/agent|/signing|/storage)?|/users|/profile(?:/security|/notifications)?|/equipment|/configs|/credentials(?:/new)?)(?:["?#])` +
	`|(?:href="|Redirect\(w, r, ")[^"]*\?tab=|href="/library\?site=|href="/devices/[^"]*/(?:shell|profiles)"|"\?tab=`)

// TestAucuneAncienneAdresse: the hub's templates and code no longer cite
// an old address as a link.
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
