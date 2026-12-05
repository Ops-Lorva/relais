// Package docs ne contient que des tests sur la documentation publique.
package docs

import (
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	// lienMarkdown : [texte](cible) ou [texte](cible "titre"), images comprises.
	lienMarkdown = regexp.MustCompile(`\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	lienHTML     = regexp.MustCompile(`(?i)<a\s[^>]*href="([^"]+)"`)
	codeEnLigne  = regexp.MustCompile("`[^`\n]*`")
)

// pagesPubliques rend les pages Markdown lues par le public, relatives à la
// racine du dépôt : README*, INSTALL.md, SECURITY.md et docs/**.
func pagesPubliques(t *testing.T, racine string) []string {
	t.Helper()
	var pages []string
	for _, motif := range []string{"README*.md", "INSTALL.md", "SECURITY.md"} {
		m, err := filepath.Glob(filepath.Join(racine, motif))
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, m...)
	}
	err := filepath.WalkDir(filepath.Join(racine, "docs"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			pages = append(pages, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return pages
}

// sansCode retire les blocs ``` et le code en ligne, où un [x](y) n'est pas
// un lien.
func sansCode(texte string) string {
	var b strings.Builder
	dansBloc := false
	for _, l := range strings.Split(texte, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			dansBloc = !dansBloc
			continue
		}
		if !dansBloc {
			b.WriteString(codeEnLigne.ReplaceAllString(l, ""))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// liensRelatifs rend les cibles locales d'une page, sans ancre.
func liensRelatifs(texte string) []string {
	var cibles []string
	texte = sansCode(texte)
	for _, re := range []*regexp.Regexp{lienMarkdown, lienHTML} {
		for _, m := range re.FindAllStringSubmatch(texte, -1) {
			c := m[1]
			if u, err := url.Parse(c); err != nil || u.Scheme != "" || strings.HasPrefix(c, "//") {
				continue
			}
			c, _, _ = strings.Cut(c, "#")
			if c != "" {
				cibles = append(cibles, c)
			}
		}
	}
	return cibles
}

func TestLiensRelatifs(t *testing.T) {
	texte := "[a](fr/index.md) [b](https://x.test/y) [c](#ancre) [d](../SECURITY.md#faille \"titre\")\n" +
		"`[e](code.md)`\n```\n[f](bloc.md)\n```\n<a href=\"en/index.md\">g</a> [h](mailto:a@example.com)\n"
	got := strings.Join(liensRelatifs(texte), " ")
	if want := "fr/index.md ../SECURITY.md en/index.md"; got != want {
		t.Fatalf("liens = %q, attendu %q", got, want)
	}
}

// TestAucunLienMort : chaque lien relatif d'une page publique mène à un
// fichier ou un dossier du dépôt.
func TestAucunLienMort(t *testing.T) {
	racine := ".."
	pages := pagesPubliques(t, racine)
	if len(pages) < 10 {
		t.Fatalf("%d pages trouvées seulement", len(pages))
	}
	for _, page := range pages {
		texte, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		for _, cible := range liensRelatifs(string(texte)) {
			chemin, err := url.PathUnescape(cible)
			if err != nil {
				t.Errorf("%s : lien illisible %q", page, cible)
				continue
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(page), chemin)); err != nil {
				rel, _ := filepath.Rel(racine, page)
				t.Errorf("%s : lien mort %q", rel, cible)
			}
		}
	}
}
