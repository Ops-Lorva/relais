package i18n

import (
	"context"
	"slices"
	"testing"
	"testing/fstest"
)

// registreTest returns a fresh registry loaded with the given files,
// without touching the packages' catalogs.
func registreTest(t *testing.T, fichiers map[string]string) *registre {
	t.Helper()
	fsys := fstest.MapFS{}
	for nom, contenu := range fichiers {
		fsys[nom] = &fstest.MapFile{Data: []byte(contenu)}
	}
	r := nouveauRegistre()
	r.enregistrer(fsys, "i18n")
	return r
}

func TestNegocier(t *testing.T) {
	cas := map[string]string{
		"es-MX,es;q=0.9,en;q=0.8": "es",
		"de-DE,fr;q=0.5":          "fr",
		"":                        "en",
		"*":                       "en",
		"fr-FR":                   "fr",
		"EN-gb":                   "en",
		"fr;q=0.2,es;q=0.8":       "es",
		"fr;q=0,de":               "en",
		"de, es ; q=0.7":          "es",
		"fr;q=abc":                "en",
	}
	for entete, veut := range cas {
		if got := Negocier(entete); got != veut {
			t.Errorf("Negocier(%q) = %q, veut %q", entete, got, veut)
		}
	}
}

func TestParametres(t *testing.T) {
	r := registreTest(t, map[string]string{
		"i18n/fr/a.json": `{"x.sur": "{0} sur {1}"}`,
		"i18n/en/a.json": `{"x.sur": "{0} of {1}"}`,
	})
	if got := r.t("fr", "x.sur", 3, 5); got != "3 sur 5" {
		t.Errorf("fr = %q", got)
	}
	if got := r.t("en", "x.sur", 3, 5); got != "3 of 5" {
		t.Errorf("en = %q", got)
	}
	if got := r.t("fr", "x.absente", 1); got != "x.absente" {
		t.Errorf("clé absente = %q", got)
	}
	if got := r.t("de", "x.sur", 1, 2); got != "x.sur" {
		t.Errorf("langue inconnue = %q", got)
	}
}

func TestPluriels(t *testing.T) {
	r := registreTest(t, map[string]string{
		"i18n/fr/a.json": `{"x.n.one": "{0} boîtier sur {1}", "x.n.other": "{0} boîtiers sur {1}"}`,
		"i18n/en/a.json": `{"x.n.one": "{0} device of {1}", "x.n.other": "{0} devices of {1}"}`,
		"i18n/es/a.json": `{"x.n.one": "{0} equipo", "x.n.other": "{0} equipos"}`,
	})
	cas := []struct {
		langue string
		n      int
		veut   string
	}{
		{"fr", 0, "0 boîtier sur 9"},
		{"fr", 1, "1 boîtier sur 9"},
		{"fr", 2, "2 boîtiers sur 9"},
		{"en", 0, "0 devices of 9"},
		{"en", 1, "1 device of 9"},
		{"en", 2, "2 devices of 9"},
		{"es", 0, "0 equipos"},
		{"es", 1, "1 equipo"},
	}
	for _, c := range cas {
		if got := r.tn(c.langue, "x.n", c.n, 9); got != c.veut {
			t.Errorf("tn(%s, %d) = %q, veut %q", c.langue, c.n, got, c.veut)
		}
	}
}

func TestDoublon(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("clé en double acceptée")
		}
	}()
	registreTest(t, map[string]string{
		"i18n/fr/a.json": `{"x.y": "un"}`,
		"i18n/fr/b.json": `{"x.y": "deux"}`,
	})
}

func TestJSONInvalide(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("JSON invalide accepté")
		}
	}()
	registreTest(t, map[string]string{"i18n/fr/a.json": `{"x.y": 3}`})
}

func TestManquantesEtConnue(t *testing.T) {
	r := registreTest(t, map[string]string{
		"i18n/fr/a.json": `{"x.a": "a", "x.b": "b", "x.n.one": "un", "x.n.other": "des"}`,
		"i18n/en/a.json": `{"x.a": "a", "x.n.one": "one", "x.n.other": "many"}`,
		"i18n/es/a.json": `{"x.a": "a", "x.b": "b", "x.c": "c", "x.n.one": "uno", "x.n.other": "unos"}`,
	})
	m := r.manquantes()
	if !slices.Equal(m["en"], []string{"x.b", "x.c"}) || !slices.Equal(m["fr"], []string{"x.c"}) {
		t.Errorf("manquantes = %v", m)
	}
	if _, ok := m["es"]; ok {
		t.Errorf("es complet signalé : %v", m["es"])
	}
	for _, c := range []string{"x.a", "x.c", "x.n"} {
		if !r.connue(c) {
			t.Errorf("%q inconnue", c)
		}
	}
	if r.connue("x.z") {
		t.Error("x.z connue")
	}
}

func TestUtilisees(t *testing.T) {
	r := nouveauRegistre()
	r.noterUtilisee("b.x")
	r.noterUtilisee("a.x")
	r.noterUtilisee("b.x")
	if got := r.utilisees(); !slices.Equal(got, []string{"a.x", "b.x"}) {
		t.Errorf("utilisees = %v", got)
	}
}

func TestContexte(t *testing.T) {
	ctx := context.Background()
	if LangueDe(ctx) != Defaut {
		t.Error("langue par défaut")
	}
	if LangueDe(AvecLangue(ctx, "es")) != "es" {
		t.Error("langue du contexte perdue")
	}
}
