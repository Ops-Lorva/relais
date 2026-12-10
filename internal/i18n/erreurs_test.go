package i18n

import (
	"fmt"
	"testing"
)

// TestErreursTraduites: a message produced by fmt from a known format is
// translated, its values kept; a "chemin : " prefix and the neighbouring
// lines and "; " segments are each translated; an unknown or
// untranslated message passes as is, never as a raw key.
func TestErreursTraduites(t *testing.T) {
	r := registreTest(t, map[string]string{
		"i18n/fr/a.json": `{"t.trop": "fichier {0} de plus de {1} Mio", "t.absent": "nom : absent", "t.lien": "{0} : lien refusé", "t.seul": "seul"}`,
		"i18n/en/a.json": `{"t.trop": "file {0} larger than {1} MiB", "t.absent": "nom: missing", "t.lien": "{0}: link refused"}`,
	})
	e := NouvellesErreurs([]Erreur{
		{"fichier %q de plus de %d Mio", "t.trop"},
		{"nom : absent", "t.absent"},
		{"%s : lien refusé", "t.lien"},
		{"seul", "t.seul"},
	})
	trop := fmt.Sprintf("fichier %q de plus de %d Mio", `a "b".txt`, 16)
	for _, c := range []struct{ langue, texte, veut string }{
		{"en", trop, `file "a \"b\".txt" larger than 16 MiB`},
		{"fr", trop, trop},
		{"en", "x/fichier.yaml : " + trop, `x/fichier.yaml : file "a \"b\".txt" larger than 16 MiB`},
		{"en", "relais-library.yaml : format : 2 ; nom : absent", "relais-library.yaml : format : 2 ; nom: missing"},
		{"en", "a : nom : absent\nb/c : lien refusé\ninconnu", "a : nom: missing\nb/c: link refused\ninconnu"},
		{"en", "fichier \"x\" de plus de 16 Mio en trop", "fichier \"x\" de plus de 16 Mio en trop"},
		{"en", "seul", "seul"}, // key without an English translation
		{"de", "nom : absent", "nom : absent"},
		{"en", "", ""},
	} {
		if g := e.traduire(r, c.langue, c.texte); g != c.veut {
			t.Errorf("%s %q :\n%q\nveut\n%q", c.langue, c.texte, g, c.veut)
		}
	}
}

// TestErreurFormatInconnu: an unsupported format verb is a bug, reported
// at load.
func TestErreurFormatInconnu(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("verbe x accepté")
		}
	}()
	NouvellesErreurs([]Erreur{{"taille %x", "t.x"}})
}
