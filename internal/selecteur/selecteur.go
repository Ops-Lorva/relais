// Package selecteur holds the logic of the sites and groups selector
// (selecteur template of internal/ui): bounded search, covered sites,
// adding and removing. It serves the user sheet, the group sheet, the
// site form and the publication target of a script; it queries the
// database directly and imports no feature package, so that each can use
// it without a cycle.
//
// The selection travels in the page's form: hidden fields <nom>.g and
// <nom>.s (one per chosen group or site), search <nom>.q. Without JS,
// each selector button submits the form with pk=<nom>:<action> ("?"
// search, "+g3" add group 3, "-s4" remove site 4): the page is
// redisplayed without recording anything. With JS (selecteur.js), the
// same actions go through GET /sites/search.
package selecteur

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Limite is the number of sites (and groups) offered at once.
const Limite = 8

// Selection is what a selector retains: groups and direct sites.
type Selection struct {
	Groupes, Sites []int64
}

// Element is a retained group or site, with its name; Sites: number of
// sites of a group.
type Element struct {
	ID    int64
	Nom   string
	Sites int
}

// Resultat is a search proposal. Via: name of the retained group that
// already covers the site (it is not added).
type Resultat struct {
	Groupe bool
	ID     int64
	Nom    string
	Sites  int
	Via    string
}

// Selecteur is the data of the selecteur template.
type Selecteur struct {
	// Nom prefixes the form's fields; Types: "gs", "g" or "s", and "gsd"
	// which also offers the default site (publication target; never in an
	// access, it is open to everyone).
	Nom, Types string
	Groupes    []Element
	Sites      []Element
	Couverts   int
	// Q, Ouvert, Resultats, Reste: search rendered by the server (without JS,
	// or fragment of /sites/search).
	Q         string
	Ouvert    bool
	Resultats []Resultat
	Reste     int
}

// AvecGroupes and AvecSites say what the selector offers.
func (s Selecteur) AvecGroupes() bool { return strings.Contains(s.Types, "g") }
func (s Selecteur) AvecSites() bool   { return strings.Contains(s.Types, "s") }

// Selection returns the retained selection (known elements only).
func (s Selecteur) Selection() Selection {
	var sel Selection
	for _, g := range s.Groupes {
		sel.Groupes = append(sel.Groupes, g.ID)
	}
	for _, x := range s.Sites {
		sel.Sites = append(sel.Sites, x.ID)
	}
	return sel
}

// Deja returns the retained selection in the form of Selection.Deja.
func (s Selecteur) Deja() string { return s.Selection().Deja() }

// Deja returns the selection as a "g1,g4,s7" string (deja parameter of
// /sites/search).
func (s Selection) Deja() string {
	var l []string
	for _, g := range s.Groupes {
		l = append(l, "g"+strconv.FormatInt(g, 10))
	}
	for _, x := range s.Sites {
		l = append(l, "s"+strconv.FormatInt(x, 10))
	}
	return strings.Join(l, ",")
}

// maxElements bounds a selection read from a request.
const maxElements = 10000

// LireDeja reads a Selection.Deja string; what is unreadable is ignored,
// duplicates removed.
func LireDeja(v string) Selection {
	var sel Selection
	for i, x := range strings.Split(v, ",") {
		if i >= maxElements {
			break
		}
		if len(x) < 2 {
			continue
		}
		id, ok := ident(x[1:])
		if !ok {
			continue
		}
		switch x[0] {
		case 'g':
			sel.Groupes = ajouter(sel.Groupes, id)
		case 's':
			sel.Sites = ajouter(sel.Sites, id)
		}
	}
	return sel
}

func ident(v string) (int64, bool) {
	id, err := strconv.ParseInt(v, 10, 64)
	return id, err == nil && id > 0
}

func ajouter(l []int64, id int64) []int64 {
	if slices.Contains(l, id) {
		return l
	}
	return append(l, id)
}

// Lire reads in the posted form the selection of selector nom, its action
// ("?", "+g3", "-s4"; "" if pk does not target it) and its search.
func Lire(r *http.Request, nom string) (sel Selection, action, q string) {
	r.ParseForm()
	for i, v := range r.PostForm[nom+".g"] {
		if id, ok := ident(v); ok && i < maxElements {
			sel.Groupes = ajouter(sel.Groupes, id)
		}
	}
	for i, v := range r.PostForm[nom+".s"] {
		if id, ok := ident(v); ok && i < maxElements {
			sel.Sites = ajouter(sel.Sites, id)
		}
	}
	if a, ok := strings.CutPrefix(r.PostFormValue("pk"), nom+":"); ok {
		action = a
	}
	return sel, action, strings.TrimSpace(r.PostFormValue(nom + ".q"))
}

// Types returns the offered types, "gs" if t is not recognised.
func Types(t string) string {
	switch t {
	case "g", "s", "gsd":
		return t
	}
	return "gs"
}

// avecDefaut says whether the types offer the default site.
func avecDefaut(types string) bool { return strings.Contains(types, "d") }

// filtreDefaut returns the SQL condition on sites that rules out the
// default site, unless the types offer it.
func filtreDefaut(types string) string {
	if avecDefaut(types) {
		return "1"
	}
	return "par_defaut = 0"
}

// Appliquer applies action a to sel: "+gN" adds a current group and
// removes from the direct list the sites it covers; "+sN" adds an
// existing site that no retained group covers (never the default site,
// open to everyone); "-gN", "-sN" remove. Any other action leaves sel as
// is.
func Appliquer(ctx context.Context, d *app.Deps, sel Selection, a string) (Selection, error) {
	return AppliquerTypes(ctx, d, "gs", sel, a)
}

// AppliquerTypes is Appliquer for a selector of given types: with "gsd",
// "+sN" also accepts the default site.
func AppliquerTypes(ctx context.Context, d *app.Deps, types string, sel Selection, a string) (Selection, error) {
	if len(a) < 3 || (a[0] != '+' && a[0] != '-') {
		return sel, nil
	}
	id, ok := ident(a[2:])
	if !ok {
		return sel, nil
	}
	sel = Selection{Groupes: slices.Clone(sel.Groupes), Sites: slices.Clone(sel.Sites)}
	enleve := func(l []int64) []int64 { return slices.DeleteFunc(l, func(x int64) bool { return x == id }) }
	switch a[:2] {
	case "-g":
		sel.Groupes = enleve(sel.Groupes)
	case "-s":
		sel.Sites = enleve(sel.Sites)
	case "+g":
		if !groupeEnCours(ctx, d, id) {
			return sel, nil
		}
		couverts, err := sitesDesGroupes(ctx, d, []int64{id})
		if err != nil {
			return sel, err
		}
		sel.Groupes = ajouter(sel.Groupes, id)
		sel.Sites = slices.DeleteFunc(sel.Sites, func(s int64) bool { return couverts[s] })
	case "+s":
		var n int
		if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE id = ? AND `+filtreDefaut(Types(types)), id).Scan(&n); err != nil || n == 0 {
			return sel, err
		}
		couverts, err := sitesDesGroupes(ctx, d, sel.Groupes)
		if err != nil || couverts[id] {
			return sel, err
		}
		sel.Sites = ajouter(sel.Sites, id)
	}
	return sel, nil
}

func groupeEnCours(ctx context.Context, d *app.Deps, id int64) bool {
	var n int
	d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM groupes_en_cours WHERE id = ?`, id).Scan(&n)
	return n > 0
}

// jsonIDs returns the identifiers as a JSON array, for json_each.
func jsonIDs(l []int64) string {
	if l == nil {
		l = []int64{}
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// sitesDesGroupes returns the sites of the given current groups.
func sitesDesGroupes(ctx context.Context, d *app.Deps, groupes []int64) (map[int64]bool, error) {
	m := map[int64]bool{}
	if len(groupes) == 0 {
		return m, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT DISTINCT site_id FROM groupe_sites_en_cours
		WHERE groupe_id IN (SELECT value FROM json_each(?))`, jsonIDs(groupes))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		m[s] = true
	}
	return m, rows.Err()
}

// Couverts returns the number of distinct sites covered by the selection:
// existing direct sites and sites of the current groups.
func Couverts(ctx context.Context, d *app.Deps, sel Selection) (int, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
		SELECT id FROM sites WHERE id IN (SELECT value FROM json_each(?))
		UNION SELECT site_id FROM groupe_sites_en_cours WHERE groupe_id IN (SELECT value FROM json_each(?)))`,
		jsonIDs(sel.Sites), jsonIDs(sel.Groupes)).Scan(&n)
	return n, err
}

// plier returns s comparable regardless of case.
func plier(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Chercher returns the proposals for q according to the types: current
// groups then sites whose name contains q (except the default site,
// unless types "gsd"), Limite
// of each at most, outside the selection; reste is the number of proposals beyond. A site covered
// by a retained group carries Via.
func Chercher(ctx context.Context, d *app.Deps, types, q string, sel Selection) (l []Resultat, reste int, err error) {
	types, q = Types(types), plier(q)
	if strings.Contains(types, "g") {
		gs, err := groupes(ctx, d, ``)
		if err != nil {
			return nil, 0, err
		}
		n := 0
		for _, g := range gs {
			if slices.Contains(sel.Groupes, g.ID) || !strings.Contains(plier(g.Nom), q) {
				continue
			}
			if n++; n > Limite {
				reste++
				continue
			}
			l = append(l, Resultat{Groupe: true, ID: g.ID, Nom: g.Nom, Sites: g.Sites})
		}
	}
	if !strings.Contains(types, "s") {
		return l, reste, nil
	}
	via := map[int64]string{}
	if len(sel.Groupes) > 0 {
		rows, err := d.DB.QueryContext(ctx, `SELECT gs.site_id, g.nom FROM groupe_sites_en_cours gs JOIN groupes_en_cours g ON g.id = gs.groupe_id
			WHERE gs.groupe_id IN (SELECT value FROM json_each(?)) ORDER BY g.nom COLLATE NOCASE DESC, g.id DESC`, jsonIDs(sel.Groupes))
		if err != nil {
			return nil, 0, err
		}
		for rows.Next() {
			var s int64
			var nom string
			if err := rows.Scan(&s, &nom); err != nil {
				rows.Close()
				return nil, 0, err
			}
			via[s] = nom
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, 0, err
		}
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM sites WHERE `+filtreDefaut(types)+` AND id NOT IN (SELECT value FROM json_each(?))
		ORDER BY nom COLLATE NOCASE, id`, jsonIDs(sel.Sites))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var r Resultat
		if err := rows.Scan(&r.ID, &r.Nom); err != nil {
			return nil, 0, err
		}
		if !strings.Contains(plier(r.Nom), q) {
			continue
		}
		if n++; n > Limite {
			reste++
			continue
		}
		r.Via = via[r.ID]
		l = append(l, r)
	}
	return l, reste, rows.Err()
}

// groupes returns the current groups (SQL filter on g), with their number
// of sites, by name.
func groupes(ctx context.Context, d *app.Deps, filtre string, args ...any) ([]Element, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT g.id, g.nom, (SELECT COUNT(*) FROM groupe_sites_en_cours s WHERE s.groupe_id = g.id)
		FROM groupes_en_cours g`+filtre+` ORDER BY g.nom COLLATE NOCASE, g.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Element
	for rows.Next() {
		var e Element
		if err := rows.Scan(&e.ID, &e.Nom, &e.Sites); err != nil {
			return nil, err
		}
		l = append(l, e)
	}
	return l, rows.Err()
}

// Construire returns selector nom (types t) that retains sel: names of the
// current groups and of the existing sites (the rest is set aside),
// covered sites.
func Construire(ctx context.Context, d *app.Deps, nom, t string, sel Selection) (Selecteur, error) {
	s := Selecteur{Nom: nom, Types: Types(t)}
	var err error
	if len(sel.Groupes) > 0 {
		if s.Groupes, err = groupes(ctx, d, ` WHERE g.id IN (SELECT value FROM json_each(?))`, jsonIDs(sel.Groupes)); err != nil {
			return s, err
		}
	}
	if len(sel.Sites) > 0 {
		rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM sites WHERE id IN (SELECT value FROM json_each(?))
			ORDER BY nom COLLATE NOCASE, id`, jsonIDs(sel.Sites))
		if err != nil {
			return s, err
		}
		defer rows.Close()
		for rows.Next() {
			var e Element
			if err := rows.Scan(&e.ID, &e.Nom); err != nil {
				return s, err
			}
			s.Sites = append(s.Sites, e)
		}
		if err := rows.Err(); err != nil {
			return s, err
		}
	}
	s.Couverts, err = Couverts(ctx, d, s.Selection())
	return s, err
}

// Ouvrir sets on s the search q rendered by the server.
func (s *Selecteur) Ouvrir(ctx context.Context, d *app.Deps, q string) error {
	var err error
	s.Q, s.Ouvert = q, true
	s.Resultats, s.Reste, err = Chercher(ctx, d, s.Types, q, s.Selection())
	return err
}
