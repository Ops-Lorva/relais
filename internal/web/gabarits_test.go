package web

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fichiersDuHub walks the hub's files (excluding "_" folders and the
// box's local page) whose path satisfies garder.
func fichiersDuHub(t *testing.T, garder func(string) bool, f func(chemin string, contenu []byte)) {
	t.Helper()
	err := filepath.WalkDir("..", func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && (strings.HasPrefix(e.Name(), "_") || p == filepath.Join("..", "agent")) {
			return filepath.SkipDir
		}
		if e.IsDir() || !garder(p) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f(p, b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// paragrapheTraduit is a paragraph whose text comes from a catalog: a
// help text. Messages ({{.}}) and data remain allowed.
var paragrapheTraduit = regexp.MustCompile(`<p[ >][^<]*\{\{tn? "[^"]+"`)

// aidesPermises are the paragraphs kept on purpose: the caption of each
// copyable block of the field access.
var aidesPermises = map[string]bool{
	"profile.ssh.known_hosts": true, "profile.ssh.config": true,
	"profile.ssh_config.include": true, "profile.ssh_config.curl": true,
}

// TestAucunParagrapheDAide: no page of the hub explains in so many words
// what it does (sober interface), except for an allow list.
func TestAucunParagrapheDAide(t *testing.T) {
	cle := regexp.MustCompile(`\{\{tn? "([^"]+)"`)
	fichiersDuHub(t, func(p string) bool { return strings.HasSuffix(p, ".html") }, func(p string, b []byte) {
		for i, l := range strings.Split(string(b), "\n") {
			for _, m := range paragrapheTraduit.FindAllString(l, -1) {
				if k := cle.FindStringSubmatch(m); k != nil && aidesPermises[k[1]] {
					continue
				}
				t.Errorf("%s:%d : paragraphe d'aide %q", p, i+1, m)
			}
		}
	})
}

// lexiqueRetire are the terms that 0.7 replaced (design note, § 3.6).
// "Parc" remains the name of the settings group that goes to the boxes
// (ui.settings.group.fleet), as in the prototype.
var lexiqueRetire = regexp.MustCompile(`\bParc\b|Mon profil|(?i:clés? de publication)|Stockage du hub`)

// TestLexique: the French catalogs no longer use the old lexicon.
func TestLexique(t *testing.T) {
	fichiersDuHub(t, func(p string) bool {
		return strings.HasSuffix(p, ".json") && strings.Contains(p, string(filepath.Separator)+"fr"+string(filepath.Separator))
	}, func(p string, b []byte) {
		var c map[string]string
		if err := json.Unmarshal(b, &c); err != nil {
			t.Errorf("%s : %v", p, err)
			return
		}
		for k, v := range c {
			if k == "ui.settings.group.fleet" {
				continue
			}
			if m := lexiqueRetire.FindString(v); m != "" {
				t.Errorf("%s : %s = %q (« %s »)", p, k, v, m)
			}
		}
	})
}
