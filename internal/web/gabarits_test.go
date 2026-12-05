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

// fichiersDuHub parcourt les fichiers du hub (hors dossiers « _ » et
// page locale du boîtier) dont le chemin satisfait garder.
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

// paragrapheTraduit est un paragraphe dont le texte vient d'un catalogue :
// un texte d'aide. Les messages ({{.}}) et les données restent permis.
var paragrapheTraduit = regexp.MustCompile(`<p[ >][^<]*\{\{tn? "[^"]+"`)

// aidesPermises sont les paragraphes gardés à dessein : la légende de
// chaque bloc à copier de l'accès terrain.
var aidesPermises = map[string]bool{
	"profile.ssh.known_hosts": true, "profile.ssh.config": true,
	"profile.ssh_config.include": true, "profile.ssh_config.curl": true,
}

// TestAucunParagrapheDAide : aucune page du hub n'explique en toutes
// lettres ce qu'elle fait (interface sobre), hors liste blanche.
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

// lexiqueRetire sont les termes que la 0.7 a remplacés (note de
// conception, § 3.6). « Parc » reste le nom du groupe de réglages qui part
// vers les boîtiers (ui.settings.group.fleet), comme au prototype.
var lexiqueRetire = regexp.MustCompile(`\bParc\b|Mon profil|(?i:clés? de publication)|Stockage du hub`)

// TestLexique : les catalogues français n'emploient plus l'ancien lexique.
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
