// Package selecteur tient la logique du sélecteur de sites et de groupes
// (gabarit selecteur de internal/ui) : recherche bornée, sites couverts,
// ajout et retrait. Il sert la fiche utilisateur, la fiche groupe, le
// formulaire de site et la cible de publication d'un script ; il
// interroge la base directement et n'importe aucun paquet de
// fonctionnalité, pour que chacun puisse l'utiliser sans cycle.
//
// La sélection voyage dans le formulaire de la page : champs cachés
// <nom>.g et <nom>.s (un par groupe ou site choisi), recherche <nom>.q.
// Sans JS, chaque bouton du sélecteur soumet le formulaire avec
// pk=<nom>:<action> (« ? » chercher, « +g3 » ajouter le groupe 3, « -s4 »
// retirer le site 4) : la page se réaffiche sans rien enregistrer. Avec
// JS (selecteur.js), les mêmes actions passent par GET /sites/search.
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

// Limite est le nombre de sites (et de groupes) proposés à la fois.
const Limite = 8

// Selection est ce qu'un sélecteur retient : groupes et sites directs.
type Selection struct {
	Groupes, Sites []int64
}

// Element est un groupe ou un site retenu, avec son nom ; Sites : nombre
// de sites d'un groupe.
type Element struct {
	ID    int64
	Nom   string
	Sites int
}

// Resultat est une proposition de la recherche. Via : nom du groupe
// retenu qui couvre déjà le site (il ne s'ajoute pas).
type Resultat struct {
	Groupe bool
	ID     int64
	Nom    string
	Sites  int
	Via    string
}

// Selecteur est la donnée du gabarit selecteur.
type Selecteur struct {
	// Nom préfixe les champs du formulaire ; Types : « gs », « g » ou
	// « s », et « gsd » qui propose aussi le site par défaut (cible de
	// publication ; jamais dans un accès, il est ouvert à tous).
	Nom, Types string
	Groupes    []Element
	Sites      []Element
	Couverts   int
	// Q, Ouvert, Resultats, Reste : recherche rendue par le serveur (sans
	// JS, ou fragment de /sites/search).
	Q         string
	Ouvert    bool
	Resultats []Resultat
	Reste     int
}

// AvecGroupes et AvecSites disent ce que le sélecteur propose.
func (s Selecteur) AvecGroupes() bool { return strings.Contains(s.Types, "g") }
func (s Selecteur) AvecSites() bool   { return strings.Contains(s.Types, "s") }

// Selection rend la sélection retenue (éléments connus seulement).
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

// Deja rend la sélection retenue sous la forme de Selection.Deja.
func (s Selecteur) Deja() string { return s.Selection().Deja() }

// Deja rend la sélection en une chaîne « g1,g4,s7 » (paramètre deja de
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

// maxElements borne une sélection lue d'une requête.
const maxElements = 10000

// LireDeja lit une chaîne de Selection.Deja ; ce qui est illisible est
// ignoré, les doublons retirés.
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

// Lire lit dans le formulaire posté la sélection du sélecteur nom, son
// action (« ? », « +g3 », « -s4 » ; "" si pk ne le vise pas) et sa
// recherche.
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

// Types rend les types proposés, « gs » si t n'est pas reconnu.
func Types(t string) string {
	switch t {
	case "g", "s", "gsd":
		return t
	}
	return "gs"
}

// avecDefaut dit si les types proposent le site par défaut.
func avecDefaut(types string) bool { return strings.Contains(types, "d") }

// filtreDefaut rend la condition SQL sur sites qui écarte le site par
// défaut, sauf si les types le proposent.
func filtreDefaut(types string) string {
	if avecDefaut(types) {
		return "1"
	}
	return "par_defaut = 0"
}

// Appliquer applique l'action a à sel : « +gN » ajoute un groupe en cours
// et retire de la liste directe les sites qu'il couvre ; « +sN » ajoute
// un site existant qu'aucun groupe retenu ne couvre (jamais le site par
// défaut, ouvert à tous) ; « -gN », « -sN » retirent. Toute autre action
// laisse sel tel quel.
func Appliquer(ctx context.Context, d *app.Deps, sel Selection, a string) (Selection, error) {
	return AppliquerTypes(ctx, d, "gs", sel, a)
}

// AppliquerTypes est Appliquer pour un sélecteur de types donnés : avec
// « gsd », « +sN » accepte aussi le site par défaut.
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

// jsonIDs rend les identifiants en tableau JSON, pour json_each.
func jsonIDs(l []int64) string {
	if l == nil {
		l = []int64{}
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// sitesDesGroupes rend les sites des groupes en cours donnés.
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

// Couverts rend le nombre de sites distincts couverts par la sélection :
// sites directs existants et sites des groupes en cours.
func Couverts(ctx context.Context, d *app.Deps, sel Selection) (int, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
		SELECT id FROM sites WHERE id IN (SELECT value FROM json_each(?))
		UNION SELECT site_id FROM groupe_sites_en_cours WHERE groupe_id IN (SELECT value FROM json_each(?)))`,
		jsonIDs(sel.Sites), jsonIDs(sel.Groupes)).Scan(&n)
	return n, err
}

// plier rend s comparable sans tenir compte de la casse.
func plier(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Chercher rend les propositions pour q selon les types : groupes en
// cours puis sites dont le nom contient q (hors site par défaut, sauf
// types « gsd »), Limite
// de chaque au plus, hors sélection ; reste est le nombre de propositions au-delà. Un site couvert
// par un groupe retenu porte Via.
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

// groupes rend les groupes en cours (filtre SQL sur g), avec leur nombre
// de sites, par nom.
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

// Construire rend le sélecteur nom (types t) qui retient sel : noms des
// groupes en cours et des sites existants (le reste est écarté), sites
// couverts.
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

// Ouvrir pose sur s la recherche q rendue par le serveur.
func (s *Selecteur) Ouvrir(ctx context.Context, d *app.Deps, q string) error {
	var err error
	s.Q, s.Ouvert = q, true
	s.Resultats, s.Reste, err = Chercher(ctx, d, s.Types, q, s.Selection())
	return err
}
