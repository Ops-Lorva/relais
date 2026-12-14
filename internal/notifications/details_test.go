package notifications

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// detailPublie is a detail key found at a call site, with its literal
// value ("" when computed).
type detailPublie struct {
	cle, valeur, ou string
}

// detailsPublies scans the hub's sources (internal/, tests and
// underscore folders left out) for the details of the published events:
// the Detail field of an evenements.Evenement literal (a map literal, or
// a variable whose map literals are read in the same function), and the
// assignments X.Detail["k"] = ….
func detailsPublies(t *testing.T) []detailPublie {
	t.Helper()
	var l []detailPublie
	fset := token.NewFileSet()
	err := filepath.WalkDir("..", func(chemin string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if n := e.Name(); chemin != ".." && (strings.HasPrefix(n, "_") || strings.HasPrefix(n, ".") || n == "testdata") {
				return filepath.SkipDir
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
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			variables := map[string]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					if s, ok := n.Type.(*ast.SelectorExpr); !ok || s.Sel.Name != "Evenement" {
						return true
					}
					for _, elt := range n.Elts {
						kv, ok := elt.(*ast.KeyValueExpr)
						if k, _ := kv.Key.(*ast.Ident); !ok || k == nil || k.Name != "Detail" {
							continue
						}
						switch v := kv.Value.(type) {
						case *ast.CompositeLit:
							l = append(l, clesCarte(fset, v)...)
						case *ast.Ident:
							variables[v.Name] = true
						}
					}
				case *ast.AssignStmt:
					for _, g := range n.Lhs {
						ix, ok := g.(*ast.IndexExpr)
						if !ok {
							continue
						}
						if s, ok := ix.X.(*ast.SelectorExpr); ok && s.Sel.Name == "Detail" {
							if k, ok := chaine(ix.Index); ok {
								l = append(l, detailPublie{cle: k, ou: fset.Position(n.Pos()).String()})
							}
						}
					}
				}
				return true
			})
			if len(variables) == 0 {
				continue
			}
			// The variables handed as Detail: their map literals and their
			// index assignments in the same function.
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				a, ok := n.(*ast.AssignStmt)
				if !ok {
					return true
				}
				for i, g := range a.Lhs {
					switch g := g.(type) {
					case *ast.Ident:
						if variables[g.Name] && i < len(a.Rhs) {
							if c, ok := a.Rhs[i].(*ast.CompositeLit); ok {
								l = append(l, clesCarte(fset, c)...)
							}
						}
					case *ast.IndexExpr:
						if v, ok := g.X.(*ast.Ident); ok && variables[v.Name] {
							if k, ok := chaine(g.Index); ok {
								l = append(l, detailPublie{cle: k, ou: fset.Position(a.Pos()).String()})
							}
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// clesCarte returns the keys of a map[string]string literal, with their
// literal values.
func clesCarte(fset *token.FileSet, c *ast.CompositeLit) []detailPublie {
	var l []detailPublie
	for _, elt := range c.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		k, ok := chaine(kv.Key)
		if !ok {
			continue
		}
		v, _ := chaine(kv.Value)
		l = append(l, detailPublie{cle: k, valeur: v, ou: fset.Position(kv.Pos()).String()})
	}
	return l
}

func chaine(e ast.Expr) (string, bool) {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(b.Value)
	return s, err == nil
}

// existe says whether cle is translated in langue.
func existe(langue, cle string) bool { return i18n.T(langue, cle) != cle }

// TestPublishedDetailsHaveLabels: every detail key published by the hub
// has a label in each language, unless it is hidden; every literal value
// has a translation.
func TestPublishedDetailsHaveLabels(t *testing.T) {
	publies := detailsPublies(t)
	// The scan must see the call sites, or it proves nothing.
	vus := map[string]bool{}
	for _, p := range publies {
		vus[p.cle] = true
	}
	for _, k := range []string{"absent", "nom", "adresse", "held_back", "erreur", "port", "engine", "groupe", "tunnel_reseau", "equipment"} {
		if !vus[k] {
			t.Errorf("clé %q non trouvée par le parcours des sources", k)
		}
	}
	for _, p := range publies {
		if detailsCaches[p.cle] {
			continue
		}
		for _, langue := range i18n.Langues {
			if !existe(langue, "notifications.detail."+p.cle) {
				t.Errorf("%s : %s sans notifications.detail.%s", p.ou, langue, p.cle)
			}
			if p.valeur != "" && !existe(langue, "notifications.value."+p.cle+"."+p.valeur) {
				t.Errorf("%s : %s sans notifications.value.%s.%s", p.ou, langue, p.cle, p.valeur)
			}
		}
	}
}

// TestCatalogEventsHaveTexts: every notified event has a subject and a
// sentence in each language.
func TestCatalogEventsHaveTexts(t *testing.T) {
	for _, def := range evenements.Catalogue {
		for _, langue := range i18n.Langues {
			for _, s := range []string{".subject", ".text"} {
				if cle := "notifications.event." + string(def.Type) + s; !existe(langue, cle) {
					t.Errorf("%s sans %s", langue, cle)
				}
			}
		}
	}
}

// lignes returns the details as "label=value".
func lignes(details []Detail) []string {
	var l []string
	for _, x := range details {
		l = append(l, x.Libelle+"="+x.Valeur)
	}
	return l
}

// TestMessagesReadable: what a recipient reads for the events whose
// details were raw.
func TestMessagesReadable(t *testing.T) {
	quand := time.Date(2026, 12, 14, 15, 42, 0, 0, time.UTC)
	cas := []struct {
		nom        string
		e          evenements.Evenement
		langue     string
		phrase     string
		attendu    []string
		sansPhrase []string
	}{
		{"console série", evenements.Evenement{Type: evenements.TerminalOuvert, Acteur: "Bruno", Detail: map[string]string{"port": "Console 1"}},
			"en", "", []string{"Port=Console 1"}, nil},
		{"shell", evenements.Evenement{Type: evenements.TerminalOuvert, Acteur: "Bruno", Detail: map[string]string{"type": "shell"}},
			"es", "", []string{"Tipo=Shell"}, nil},
		{"écran web : moteur caché", evenements.Evenement{Type: evenements.TerminalOuvert, Acteur: "Bruno",
			Detail: map[string]string{"type": "web", "adresse": "192.0.2.10", "engine": "hub"}},
			"en", "", []string{"Address=192.0.2.10", "Type=Web screen"}, nil},
		{"version des réglages cachée", evenements.Evenement{Type: evenements.ReglagesModifies, Acteur: "Bruno", Detail: map[string]string{"version": "42"}},
			"fr", "", nil, nil},
		{"acteur système traduit", evenements.Evenement{Type: evenements.TunnelRenumerote, Acteur: "système",
			Detail: map[string]string{"ancien": "10.99.0.0/24", "nouveau": "10.98.0.0/24"}},
			"en", "", []string{"Old=10.99.0.0/24", "New=10.98.0.0/24"}, []string{"système"}},
		{"réglages par le système", evenements.Evenement{Type: evenements.ReglagesModifies, Acteur: "système"},
			"es", "sistema modificó los ajustes del hub.", nil, []string{"système"}},
		{"rétention : toutes gardées avant", evenements.Evenement{Type: evenements.HubSauvegardeRetention, Acteur: "Bruno",
			Detail: map[string]string{"motif": "baisse", "avant": "0", "garder": "5"}},
			"en", "", []string{"Before=All", "Archives kept=5", "Reason=Retention lowered"}, nil},
		{"mise à jour : sans réponse", evenements.Evenement{Type: evenements.MajAgentEchec, Detail: map[string]string{"version": "1.6.3", "raison": "sans_reponse"}},
			"en", "", []string{"Reason=No answer in 30 min", "Version=1.6.3"}, nil},
		{"mise à jour : rétrogradation", evenements.Evenement{Type: evenements.MajAgentEchec, Detail: map[string]string{"version": "1.6.3", "raison": "retrogradation"}},
			"es", "", []string{"Motivo=Versión más antigua que la instalada, rechazada por el equipo", "Versión=1.6.3"}, nil},
		{"profil : passerelle", evenements.Evenement{Type: evenements.BoitierProfilRetour,
			Detail: map[string]string{"profil": "Atelier", "raison": "passerelle injoignable", "precedent": "DHCP"}},
			"en", "Relais-04 · Clinique Nord went back to its previous network profile.", []string{"Previous profile=DHCP", "Profile=Atelier", "Reason=Gateway unreachable"}, nil},
		{"profil : activation", evenements.Evenement{Type: evenements.BoitierProfilRetour,
			Detail: map[string]string{"profil": "Atelier", "raison": "activation impossible : eth1 absent"}},
			"es", "", []string{"Perfil=Atelier", "Motivo=Activación imposible: eth1 absent"}, nil},
		{"isolement : noyau", evenements.Evenement{Type: evenements.IsolementReseau, Detail: map[string]string{"nom": "Relais-04",
			"raison": "noyau 5.4.0 antérieur à 5.7 : RestrictNetworkInterfaces est ignoré, le tunnel reste ouvert aux scripts"}},
			"en", "", []string{"Reason=Kernel 5.4.0 older than 5.7"}, nil},
		{"isolement : cgroup", evenements.Evenement{Type: evenements.IsolementReseau, Detail: map[string]string{"nom": "Relais-04",
			"raison": "cgroup v2 absent : RestrictNetworkInterfaces est ignoré, le tunnel reste ouvert aux scripts"}},
			"es", "", []string{"Motivo=Sin cgroup v2"}, nil},
		{"PIN refusés : l'identifiant une seule fois", evenements.Evenement{Type: evenements.BoitierPINRefuse, Acteur: "Relais-04",
			Detail: map[string]string{"identifiant": "jdupont", "refus": "3"}},
			"en", "Several PINs refused in a row on Relais-04 · Clinique Nord.", []string{"Username=jdupont", "Refusals in a row=3"}, nil},
		{"technicien : retenus", evenements.Evenement{Type: evenements.BoitierTechnicien, Acteur: "Léa",
			Detail: map[string]string{"action": "entree", "origine": "web", "held_back": "4"}},
			"fr", "", []string{"Action=Entrée", "Non notifiés=4", "Origine=Interface web"}, nil},
		{"technicien : sortie", evenements.Evenement{Type: evenements.BoitierTechnicien, Acteur: "Léa",
			Detail: map[string]string{"action": "sortie", "origine": "web"}},
			"fr", "Léa a quitté le mode technicien sur Relais-04 · Clinique Nord.", []string{"Action=Sortie", "Origine=Interface web"}, []string{"est passé"}},
		{"technicien : sortie, en", evenements.Evenement{Type: evenements.BoitierTechnicien, Acteur: "Léa",
			Detail: map[string]string{"action": "sortie", "origine": "web"}},
			"en", "Léa left technician mode on Relais-04 · Clinique Nord.", []string{"Action=Left", "Source=Web interface"}, []string{"switched"}},
	}
	for _, c := range cas {
		c.e.Quand = quand
		sujet, phrase, details := rediger(c.langue, c.e, "Relais-04", "Clinique Nord", "")
		if got := lignes(details); !slices.Equal(got, c.attendu) {
			t.Errorf("%s : détails %q, attendu %q", c.nom, got, c.attendu)
		}
		if c.phrase != "" && !strings.HasSuffix(phrase, c.phrase) {
			t.Errorf("%s : phrase %q", c.nom, phrase)
		}
		for _, x := range c.sansPhrase {
			if strings.Contains(sujet+phrase, x) {
				t.Errorf("%s : %q dans %q / %q", c.nom, x, sujet, phrase)
			}
		}
	}
}
