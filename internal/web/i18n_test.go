package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/i18n/i18ntest"
	"github.com/Ops-Lorva/relais/internal/passerelle"
)

// routeurEtDeps does what routeur does, also returning the dependencies.
func routeurEtDeps(t *testing.T) (*app.Deps, http.Handler) {
	t.Helper()
	d := apptest.Deps(t)
	hash, err := auth.HacherMotDePasse("un mot de passe long")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('lea@example.test', 'Léa', 'admin', ?, ?)`,
		hash, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	return d, Nouveau(d, passerelle.New(d))
}

// TestCataloguesComplets: each key exists in every language.
func TestCataloguesComplets(t *testing.T) {
	for langue, cles := range i18n.Manquantes() {
		t.Errorf("%s : %d clé(s) manquante(s) : %s", langue, len(cles), strings.Join(cles, ", "))
	}
}

// TestClesUtiliseesConnues: each literal key of a template ({{t "…"}},
// {{tn "…"}}) or of an i18n.T, TN, TC call in internal/**/*.go (excluding
// tests, internal/agent and internal/_archive) exists in the catalogs.
func TestClesUtiliseesConnues(t *testing.T) {
	if len(i18n.Utilisees()) == 0 {
		t.Fatal("aucune clé relevée dans les gabarits")
	}
	for _, cle := range i18n.Utilisees() {
		if !i18n.Connue(cle) {
			t.Errorf("gabarit : clé %q inconnue", cle)
		}
	}
	// The box's catalogs are not loaded by the hub: their keys are checked
	// on the agent side (internal/agent/web, TestClesCodeAgent).
	// Archived code (internal/_archive) is no longer compiled: its keys may
	// have gone with it.
	cles := i18ntest.ClesDuCode(t, "..", "../agent", "../_archive")
	for _, c := range cles {
		if !i18n.Connue(c.Cle) {
			t.Errorf("%s : clé %q inconnue", c.Position, c.Cle)
		}
	}
	if len(cles) == 0 {
		t.Error("aucun appel i18n.T, TN ou TC relevé")
	}
	// Keys held in Go tables (map, slice, struct), translated through a
	// variable: "library.type.other" had slipped away like this. Only
	// strings from an already seen namespace ("library."…) count: not
	// "pool.ntp.org".
	espaces := map[string]bool{}
	for _, c := range append(i18n.Utilisees(), func() (l []string) {
		for _, c := range cles {
			l = append(l, c.Cle)
		}
		return l
	}()...) {
		e, _, _ := strings.Cut(c, ".")
		espaces[e] = true
	}
	var tables []i18ntest.Cle
	for _, c := range i18ntest.ClesDesTables(t, "..", "../agent", "../_archive") {
		if e, _, _ := strings.Cut(c.Cle, "."); espaces[e] {
			tables = append(tables, c)
		}
	}
	for _, c := range tables {
		if !i18n.Connue(c.Cle) {
			t.Errorf("%s : clé %q d'une table inconnue", c.Position, c.Cle)
		}
	}
	if len(tables) == 0 {
		t.Error("aucune clé relevée dans les tables du code")
	}
}

// TestLangueDuNavigateur: before login, the language comes from
// Accept-Language, otherwise English.
func TestLangueDuNavigateur(t *testing.T) {
	h := routeur(t)
	for entete, veut := range map[string]string{"es-MX,es;q=0.9,en;q=0.8": "es", "de-DE,fr;q=0.5": "fr", "": "en"} {
		r := httptest.NewRequest("GET", "/login", nil)
		if entete != "" {
			r.Header.Set("Accept-Language", entete)
		}
		if b := servir(h, r).Body.String(); !strings.Contains(b, `<html lang="`+veut+`">`) {
			t.Errorf("Accept-Language %q : page sans lang=%s", entete, veut)
		}
	}
}

// TestLangueDeLUtilisateur: once logged in, the account's language wins
// over the browser's; an existing account is in French.
func TestLangueDeLUtilisateur(t *testing.T) {
	d, h := routeurEtDeps(t)
	c := connecter(t, d, h)
	page := func() string {
		r := httptest.NewRequest("GET", "/devices", nil)
		r.Header.Set("Accept-Language", "en")
		r.AddCookie(c)
		return servir(h, r).Body.String()
	}
	if b := page(); !strings.Contains(b, `<html lang="fr">`) || !strings.Contains(b, "Mon compte") {
		t.Errorf("compte par défaut hors du français :\n%s", b)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'es'`); err != nil {
		t.Fatal(err)
	}
	if b := page(); !strings.Contains(b, `<html lang="es">`) || !strings.Contains(b, "Mi cuenta") || !strings.Contains(b, "Actividad") {
		t.Errorf("navigation hors de l'espagnol :\n%s", b)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'de'`); err == nil {
		t.Error("langue hors liste acceptée en base")
	}
}
