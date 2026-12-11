package utilisateurs

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProfilRedirige: the old profile leads to the Accès terrain tab.
func TestProfilRedirige(t *testing.T) {
	d, h := hub(t)
	_, c := compte(t, d, "Léa", "technicien")
	if w := requete(h, "GET", "/profile", nil, c); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/account/field" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestCompteOnglets: Mon compte in three tabs; Accès terrain carries the
// identifier, PIN and keys; Préférences the language, the theme and the
// notifications.
func TestCompteOnglets(t *testing.T) {
	d, h := hub(t)
	_, c := compte(t, d, "Léa", "technicien")
	terrain := requete(h, "GET", "/account/field", nil, c).Body.String()
	for _, m := range []string{"<h1>Mon compte</h1>", `<nav class="tabs"`, `href="/account/security"`, `class="on" href="/account/field"`,
		`href="/account/preferences"`, `action="/logout"`, `action="/profile/identifier"`, `action="/profile/pin" data-elevation`,
		`action="/profile/pin/choose" data-elevation`, `action="/profile/keys"`} {
		if !strings.Contains(terrain, m) {
			t.Errorf("Accès terrain sans %q", m)
		}
	}
	for _, interdit := range []string{`name="langue"`, `action="/profile/password"`} {
		if strings.Contains(terrain, interdit) {
			t.Errorf("Accès terrain avec %q", interdit)
		}
	}
	pref := requete(h, "GET", "/account/preferences", nil, c).Body.String()
	for _, m := range []string{`class="on" href="/account/preferences"`, `action="/profile/language"`, `name="langue"`, `data-t="dark"`,
		`action="/profile/notifications"`, `name="evenements"`} {
		if !strings.Contains(pref, m) {
			t.Errorf("Préférences sans %q", m)
		}
	}
}

// TestLangueSeulementDansPreferences: no hub template, except
// Préférences, has a language field (the agent has its own interface).
// The Access tab's client invitation sets the language of the account it
// creates, never one's own.
func TestLangueSeulementDansPreferences(t *testing.T) {
	racine := ".."
	err := fs.WalkDir(os.DirFS(racine), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && p == "agent" {
			return fs.SkipDir
		}
		if e.IsDir() || !strings.HasSuffix(p, ".html") || !strings.Contains(p, "gabarits/") {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(racine, p))
		if err != nil {
			return err
		}
		if strings.Contains(string(b), `name="langue"`) && p != "utilisateurs/gabarits/preferences.html" && p != "sites/gabarits/acces.html" {
			t.Errorf("champ langue dans %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestActiviteJournalAdmin: the Journal is the admin tab of Activité.
func TestActiviteJournalAdmin(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	_, lea := compte(t, d, "Léa", "technicien")
	b := requete(h, "GET", "/audit", nil, admin).Body.String()
	for _, m := range []string{"<h1>Activité</h1>", `<nav class="tabs"`, `href="/sessions"`, `class="on" href="/audit"`, `class="filters"`} {
		if !strings.Contains(b, m) {
			t.Errorf("journal sans %q", m)
		}
	}
	if w := requete(h, "GET", "/audit", nil, lea); w.Code != http.StatusForbidden {
		t.Errorf("technicien : %d", w.Code)
	}
}
