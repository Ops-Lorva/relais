package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	_ "github.com/Ops-Lorva/relais/internal/agent/menu" // catalogues du menu SSH
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/i18n/i18ntest"
)

// TestCataloguesAgent : chaque clé des catalogues du boîtier existe dans
// les trois langues, et chaque clé littérale des gabarits et du code du
// paquet ({{t "…"}}, {{tn "…"}}, i18n.T(…, "…")) existe.
func TestCataloguesAgent(t *testing.T) {
	for langue, cles := range i18n.Manquantes() {
		t.Errorf("%s : %d clé(s) manquante(s) : %s", langue, len(cles), strings.Join(cles, ", "))
	}
	motif := regexp.MustCompile(`(?:\{\{-?\s*tn?\s+|\bt\(r,\s*|\btn\(r,\s*|i18n\.T[CN]?\([a-z.()]+,\s*)"([a-z0-9_.]+)"`)
	n := 0
	err := filepath.WalkDir(".", func(chemin string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || strings.HasSuffix(chemin, "_test.go") ||
			!(strings.HasSuffix(chemin, ".go") || strings.HasSuffix(chemin, ".html")) {
			return err
		}
		b, err := os.ReadFile(chemin)
		if err != nil {
			return err
		}
		for _, m := range motif.FindAllStringSubmatch(string(b), -1) {
			n++
			if !i18n.Connue(m[1]) {
				t.Errorf("%s : clé %q inconnue", chemin, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 20 {
		t.Fatalf("%d clés relevées seulement", n)
	}
}

// TestClesCodeAgent : chaque clé littérale d'un appel i18n.T, TN ou TC
// dans internal/agent/** (hors tests) existe dans les catalogues du
// boîtier (page web et menu SSH).
func TestClesCodeAgent(t *testing.T) {
	cles := i18ntest.ClesDuCode(t, "..")
	for _, c := range cles {
		if !i18n.Connue(c.Cle) {
			t.Errorf("%s : clé %q inconnue", c.Position, c.Cle)
		}
	}
	if len(cles) < 50 {
		t.Fatalf("%d clés relevées seulement", len(cles))
	}
}
