package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/passerelle"
)

// routeurEtDeps fait comme routeur, en rendant aussi les dépendances.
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

// TestCataloguesComplets : chaque clé existe dans toutes les langues.
func TestCataloguesComplets(t *testing.T) {
	for langue, cles := range i18n.Manquantes() {
		t.Errorf("%s : %d clé(s) manquante(s) : %s", langue, len(cles), strings.Join(cles, ", "))
	}
}

// TestClesUtiliseesConnues : chaque clé littérale d'un gabarit ({{t "…"}},
// {{tn "…"}}) ou d'un appel i18n.T, TN, TC dans internal/**/*.go (hors
// tests) existe dans les catalogues.
func TestClesUtiliseesConnues(t *testing.T) {
	if len(i18n.Utilisees()) == 0 {
		t.Fatal("aucune clé relevée dans les gabarits")
	}
	for _, cle := range i18n.Utilisees() {
		if !i18n.Connue(cle) {
			t.Errorf("gabarit : clé %q inconnue", cle)
		}
	}
	n := 0
	fset := token.NewFileSet()
	err := filepath.WalkDir("..", func(chemin string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(chemin, ".go") || strings.HasSuffix(chemin, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, chemin, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(noeud ast.Node) bool {
			appel, ok := noeud.(*ast.CallExpr)
			if !ok || len(appel.Args) < 2 {
				return true
			}
			sel, ok := appel.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "i18n" || (sel.Sel.Name != "T" && sel.Sel.Name != "TN" && sel.Sel.Name != "TC") {
				return true
			}
			lit, ok := appel.Args[1].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			cle, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Errorf("%s : %v", fset.Position(lit.Pos()), err)
				return true
			}
			n++
			if !i18n.Connue(cle) {
				t.Errorf("%s : clé %q inconnue", fset.Position(lit.Pos()), cle)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Error("aucun appel i18n.T, TN ou TC relevé")
	}
}

// TestLangueDuNavigateur : avant connexion, la langue vient
// d'Accept-Language, sinon l'anglais.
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

// TestLangueDeLUtilisateur : connecté, la langue du compte l'emporte sur
// celle du navigateur ; un compte existant est en français.
func TestLangueDeLUtilisateur(t *testing.T) {
	d, h := routeurEtDeps(t)
	c := connecter(t, d, h)
	page := func() string {
		r := httptest.NewRequest("GET", "/devices", nil)
		r.Header.Set("Accept-Language", "en")
		r.AddCookie(c)
		return servir(h, r).Body.String()
	}
	if b := page(); !strings.Contains(b, `<html lang="fr">`) || !strings.Contains(b, "Mon profil") {
		t.Errorf("compte par défaut hors du français :\n%s", b)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'es'`); err != nil {
		t.Fatal(err)
	}
	if b := page(); !strings.Contains(b, `<html lang="es">`) || !strings.Contains(b, "Mi perfil") || !strings.Contains(b, "Cerrar sesión") {
		t.Errorf("navigation hors de l'espagnol :\n%s", b)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'de'`); err == nil {
		t.Error("langue hors liste acceptée en base")
	}
}
