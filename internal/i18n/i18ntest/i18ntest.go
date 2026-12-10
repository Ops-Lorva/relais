// Package i18ntest finds, for the tests, the literal keys passed to
// i18n.T, TN and TC in the code.
package i18ntest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Cle is a key found and its position.
type Cle struct {
	Position string
	Cle      string
}

// ClesDuCode returns the literal keys of the i18n.T, TN and TC calls of
// the .go files of racine (excluding tests), outside the excluded folders
// (paths as seen under racine).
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

// formeCle: catalog key, at least three segments ("library.type.other");
// rules out file and host names ("agent.json", "example.test").
var formeCle = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){2,}$`)

// ClesDesTables returns the key-shaped literal strings (formeCle) of the
// code's tables (elements, keys and values of composite literals: map,
// slice, struct), translated further on through a variable
// (i18n.TC(ctx, table[x])), which ClesDuCode does not see. Same files and
// exclusions as ClesDuCode.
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

// FormatsDErreur returns the literal formats (first string argument) of
// the calls to errors.New, fmt.Errorf, fmt.Sprintf and to the named local
// functions in the given files: the error messages they produce, to
// compare with a translation table (i18n.Erreur).
func FormatsDErreur(t *testing.T, fichiers []string, locales ...string) []Cle {
	t.Helper()
	var formats []Cle
	fset := token.NewFileSet()
	for _, chemin := range fichiers {
		f, err := parser.ParseFile(fset, chemin, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(noeud ast.Node) bool {
			appel, ok := noeud.(*ast.CallExpr)
			if !ok || len(appel.Args) == 0 {
				return true
			}
			nom := ""
			switch fn := appel.Fun.(type) {
			case *ast.SelectorExpr:
				if x, ok := fn.X.(*ast.Ident); ok {
					nom = x.Name + "." + fn.Sel.Name
				}
			case *ast.Ident:
				if slices.Contains(locales, fn.Name) {
					nom = fn.Name
				}
			}
			if nom != "errors.New" && nom != "fmt.Errorf" && nom != "fmt.Sprintf" && !slices.Contains(locales, nom) {
				return true
			}
			lit, ok := appel.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if s, err := strconv.Unquote(lit.Value); err == nil {
				formats = append(formats, Cle{Position: fset.Position(lit.Pos()).String(), Cle: s})
			}
			return true
		})
	}
	return formats
}
