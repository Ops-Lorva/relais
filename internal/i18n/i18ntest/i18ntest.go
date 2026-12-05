// Package i18ntest relève, pour les tests, les clés littérales passées à
// i18n.T, TN et TC dans le code.
package i18ntest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Cle est une clé relevée et sa position.
type Cle struct {
	Position string
	Cle      string
}

// ClesDuCode rend les clés littérales des appels i18n.T, TN et TC des
// fichiers .go de racine (hors tests), hors des dossiers exclus (chemins
// tels que vus sous racine).
func ClesDuCode(t *testing.T, racine string, exclus ...string) []Cle {
	t.Helper()
	var cles []Cle
	fset := token.NewFileSet()
	err := filepath.WalkDir(racine, func(chemin string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			for _, x := range exclus {
				if chemin == filepath.Clean(x) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(chemin, ".go") || strings.HasSuffix(chemin, "_test.go") {
			return nil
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
			cles = append(cles, Cle{Position: fset.Position(lit.Pos()).String(), Cle: cle})
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return cles
}

// formeCle : clé de catalogue, au moins trois segments (« library.type.other ») ;
// écarte noms de fichiers et d'hôtes (« agent.json », « example.test »).
var formeCle = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){2,}$`)

// ClesDesTables rend les chaînes littérales en forme de clé (formeCle)
// des tables du code (éléments, clés et valeurs de littéraux composites :
// map, tranche, structure), traduites plus loin par une variable
// (i18n.TC(ctx, table[x])), que ClesDuCode ne voit pas. Mêmes fichiers et
// exclusions que ClesDuCode.
func ClesDesTables(t *testing.T, racine string, exclus ...string) []Cle {
	t.Helper()
	var cles []Cle
	fset := token.NewFileSet()
	err := filepath.WalkDir(racine, func(chemin string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			for _, x := range exclus {
				if chemin == filepath.Clean(x) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(chemin, ".go") || strings.HasSuffix(chemin, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, chemin, nil, 0)
		if err != nil {
			return err
		}
		noter := func(x ast.Expr) {
			lit, ok := x.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return
			}
			if cle, err := strconv.Unquote(lit.Value); err == nil && formeCle.MatchString(cle) {
				cles = append(cles, Cle{Position: fset.Position(lit.Pos()).String(), Cle: cle})
			}
		}
		ast.Inspect(f, func(noeud ast.Node) bool {
			cl, ok := noeud.(*ast.CompositeLit)
			if !ok {
				return true
			}
			for _, el := range cl.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					noter(kv.Key)
					noter(kv.Value)
					continue
				}
				noter(el)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return cles
}
