package docsite

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
)

// CheminBaies returns the address of the site's Baies tab.
func (s site) CheminBaies() string { return "/sites/" + strconv.FormatInt(s.ID, 10) + "/racks" }

// ligneBaie is a row of the rack list: the rack and its occupancy unit by
// unit, from U1 to the highest ("e" device, "p" panel, "a" power, "r"
// reserved, empty if free).
type ligneBaie struct {
	Baie
	Bandeau []string
}

// bandeau returns the occupancy of rack b, unit by unit.
func bandeau(b Baie, equipements []Equipement, reserves []Reserve) []string {
	l := make([]string, b.Hauteur)
	poser := func(position, hauteur int, c string) {
		for k := position; k < position+hauteur && k <= b.Hauteur; k++ {
			if k >= 1 {
				l[k-1] = c
			}
		}
	}
	for _, e := range equipements {
		if e.BaieID != b.ID || e.PositionU < 1 {
			continue
		}
		c := "e"
		switch {
		case e.Type == "panneau":
			c = "p"
		case e.Type == "onduleur" || e.Variante == "multiprise":
			c = "a"
		}
		poser(e.PositionU, e.HauteurU, c)
	}
	for _, x := range reserves {
		poser(x.PositionU, x.HauteurU, "r")
	}
	return l
}

// reservesDuSite returns the reserved spaces of the site's racks, per rack.
func reservesDuSite(ctx context.Context, d *app.Deps, siteID int64) (map[int64][]Reserve, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT x.baie_id, x.id, x.libelle, x.position_u, x.hauteur_u FROM site_baie_reserves x
		JOIN site_baies b ON b.id = x.baie_id WHERE b.site_id = ? AND x.retire_le IS NULL`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[int64][]Reserve{}
	for rows.Next() {
		var baie int64
		var x Reserve
		if err := rows.Scan(&baie, &x.ID, &x.Libelle, &x.PositionU, &x.HauteurU); err != nil {
			return nil, err
		}
		m[baie] = append(m[baie], x)
	}
	return m, rows.Err()
}

// saisieBaies is the window returned open in the rack list ("baie" or
// "serie", empty: none) and its input.
type saisieBaies struct {
	Fenetre string
	Baie    Baie
	// Hauteur: the input, as is.
	Hauteur string
	Serie   serieSaisie
}

// serieSaisie is the input of a series creation, as is.
type serieSaisie struct {
	Prefixe, Premier, Nombre, Hauteur, Emplacement string
}

// Apercu returns the first and last names of the series entered
// ("IDF-12 … IDF-43"), empty if the input cannot be read.
func (x serieSaisie) Apercu() string {
	premier, err := strconv.Atoi(strings.TrimSpace(x.Premier))
	nombre := entier(x.Nombre)
	if err != nil || premier < 0 || nombre < 1 || nombre > SerieMax {
		return ""
	}
	noms := Serie{Prefixe: strings.TrimSpace(x.Prefixe), Premier: premier, Nombre: nombre}.Noms()
	if len(noms) == 1 {
		return noms[0]
	}
	return noms[0] + " … " + noms[len(noms)-1]
}

type baiesDonnees struct {
	Tete   fiche.TeteSite
	Site   site
	Baies  []ligneBaie
	Saisie saisieBaies
}

func baiesPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	afficherBaies(w, r, d, s, saisieBaies{}, nil)
}

// afficherBaies returns the rack list, with window x open.
func afficherBaies(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x saisieBaies, erreur error) {
	ctx := r.Context()
	l, err := Baies(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	equipements, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	reserves, err := reservesDuSite(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	lignes := make([]ligneBaie, len(l))
	for k, b := range l {
		lignes[k] = ligneBaie{b, bandeau(b, equipements, reserves[b.ID])}
	}
	if x.Serie.Premier == "" && x.Fenetre != "serie" {
		x.Serie.Premier = "1"
	}
	afficherFormulaire(w, r, d, "baies", s.Nom, s, func(t fiche.TeteSite) any {
		t.Onglet = "racks"
		return baiesDonnees{t, s, lignes, x}
	}, erreur)
}

// saisieBaie is a rack's edit window (name, height); Ouverte: returned
// open by the server.
type saisieBaie struct {
	Ouverte bool
	Baie    Baie
	Hauteur string
}

// baiePage returns, without a script, a rack's window open: creation on
// the list (…/new), modification on the rack's page (…/edit).
func baiePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	id := objet(r)
	if id == 0 {
		afficherBaies(w, r, d, s, saisieBaies{Fenetre: "baie"}, nil)
		return
	}
	b, err := lireBaie(r.Context(), d, s.ID, id)
	if err != nil {
		echec(w, r, err)
		return
	}
	vueBaie(w, r, d, s, b, "", saisieBaie{true, b, strconv.Itoa(b.Hauteur)}, nil)
}

func baieEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	b := Baie{ID: objet(r), SiteID: s.ID, Nom: r.PostFormValue("nom"), Hauteur: entier(r.PostFormValue("hauteur")),
		Emplacement: r.PostFormValue("emplacement"), Note: r.PostFormValue("note")}
	if b.ID < 0 {
		introuvable(w, r)
		return
	}
	var avant Baie
	if b.ID > 0 {
		var err error
		if avant, err = lireBaie(r.Context(), d, s.ID, b.ID); err != nil {
			echec(w, r, err)
			return
		}
		// The edit window only carries the name and the height: location and
		// note, absent, stay those of the rack.
		if _, ok := r.PostForm["emplacement"]; !ok {
			b.Emplacement = avant.Emplacement
		}
		if _, ok := r.PostForm["note"]; !ok {
			b.Note = avant.Note
		}
	}
	id, err := ecrireBaie(r.Context(), d, app.UtilisateurDe(r.Context()), s, b)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie) && b.ID == 0:
		afficherBaies(w, r, d, s, saisieBaies{Fenetre: "baie", Baie: b, Hauteur: r.PostFormValue("hauteur")}, err)
	case errors.As(err, &saisie):
		vueBaie(w, r, d, s, avant, "", saisieBaie{true, b, r.PostFormValue("hauteur")}, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

func baieRetirer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	if err := retirerBaie(r.Context(), d, app.UtilisateurDe(r.Context()), s, objet(r)); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.CheminBaies(), http.StatusSeeOther)
}

// seriePage returns, without a script, the list with the series window
// open.
func seriePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	afficherBaies(w, r, d, s, saisieBaies{Fenetre: "serie", Serie: serieSaisie{Premier: "1"}}, nil)
}

func serieCreer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x := serieSaisie{Prefixe: r.PostFormValue("prefixe"), Premier: r.PostFormValue("premier"), Nombre: r.PostFormValue("nombre"),
		Hauteur: r.PostFormValue("hauteur"), Emplacement: r.PostFormValue("emplacement")}
	premier, err := strconv.Atoi(x.Premier)
	if err != nil {
		premier = -1
	}
	err = creerSerie(r.Context(), d, app.UtilisateurDe(r.Context()), s, Serie{Prefixe: x.Prefixe, Premier: premier,
		Nombre: entier(x.Nombre), Hauteur: entier(x.Hauteur), Emplacement: x.Emplacement})
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherBaies(w, r, d, s, saisieBaies{Fenetre: "serie", Serie: x}, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminBaies(), http.StatusSeeOther)
	}
}

// unite is a free unit of the front view; bloc a placed device. Ligne:
// the grid line, 1 at the top.
type unite struct{ U, Ligne int }

type blocBaie struct {
	Equipement
	Ligne int
}

// blocReserve is a reserved space of the front view.
type blocReserve struct {
	Reserve
	Ligne int
}

type baieVueDonnees struct {
	Tete        fiche.TeteSite
	Site        site
	Baie        Baie
	Unites      []unite // all of them, from top to bottom
	Libres      []unite
	Blocs       []blocBaie
	Reserves    []blocReserve
	Equipements []Equipement // those of the site, for placement
	Types       []string     // what can be created from the rack
	Nom, Type   string       // the creation in progress, to display again
	// Choix: the devices offered for placement; Mode, Saisie, Libelle: the
	// current input of the add window; Ouvert: it is displayed (unit chosen,
	// add requested or input refused).
	Choix                 []choixBaie
	Modes                 []string
	Mode, Saisie, Libelle string
	Ouvert                bool
	Photos                []Photo
	// U, A: the prefilled placement range (from unit U to unit A).
	U, A  string
	Ecrit bool
	// Contenu: what the rack holds, from top to bottom; Modif: the edit
	// window.
	Contenu []contenuBaie
	Modif   saisieBaie
}

// contenuBaie is a line of a rack's contents: the units ("U5", "U3–4"),
// the name, and whether it is a reserved space.
type contenuBaie struct {
	U, Nom  string
	Reserve bool
	haut    int
}

func afficherBaieVue(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, b Baie, u string, erreur error) {
	vueBaie(w, r, d, s, b, u, saisieBaie{Baie: b, Hauteur: strconv.Itoa(b.Hauteur)}, erreur)
}

// unites returns the units from position to position+hauteur-1: "U5", "U3–4".
func unites(position, hauteur int) string {
	if hauteur <= 1 {
		return "U" + strconv.Itoa(position)
	}
	return "U" + strconv.Itoa(position) + "–" + strconv.Itoa(position+hauteur-1)
}

// vueBaie returns a rack's page, with the edit window according to modif.
func vueBaie(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, b Baie, u string, modif saisieBaie, erreur error) {
	ctx := r.Context()
	x := baieVueDonnees{Site: s, Baie: b, U: u, A: r.PostFormValue("a"), Ecrit: app.UtilisateurDe(ctx).Peut(droits.SiteDocumenter), Modif: modif,
		Types: TypesBaie, Nom: r.PostFormValue("nom"), Type: r.PostFormValue("type"),
		Mode: r.PostFormValue("mode"), Saisie: r.PostFormValue("choix"), Libelle: r.PostFormValue("libelle")}
	x.Ouvert = u != "" || r.URL.Query().Has("add") || x.Mode != ""
	if !slices.Contains(modesBaie, x.Mode) {
		x.Mode = modesBaie[0]
	}
	var err error
	if x.Equipements, err = Equipements(ctx, d, s.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if x.Photos, err = Photos(ctx, d, b.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	x.Choix, x.Modes = choixDeBaie(x.Equipements, b.ID), modesBaie
	pris := make([]bool, b.Hauteur+2)
	for _, e := range x.Equipements {
		if e.BaieID != b.ID || e.PositionU < 1 {
			continue
		}
		haut := min(e.PositionU+e.HauteurU-1, b.Hauteur)
		for k := e.PositionU; k <= haut; k++ {
			pris[k] = true
		}
		x.Blocs = append(x.Blocs, blocBaie{e, b.Hauteur - haut + 1})
		x.Contenu = append(x.Contenu, contenuBaie{U: unites(e.PositionU, e.HauteurU), Nom: e.Nom, haut: haut})
	}
	reserves, err := Reserves(ctx, d, b.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, e := range reserves {
		haut := min(e.PositionU+e.HauteurU-1, b.Hauteur)
		for k := e.PositionU; k <= haut; k++ {
			pris[k] = true
		}
		x.Reserves = append(x.Reserves, blocReserve{e, b.Hauteur - haut + 1})
		x.Contenu = append(x.Contenu, contenuBaie{U: unites(e.PositionU, e.HauteurU), Nom: e.Libelle, Reserve: true, haut: haut})
	}
	slices.SortStableFunc(x.Contenu, func(a, b contenuBaie) int { return b.haut - a.haut })
	for k := b.Hauteur; k >= 1; k-- {
		n := unite{k, b.Hauteur - k + 1}
		x.Unites = append(x.Unites, n)
		if !pris[k] {
			x.Libres = append(x.Libres, n)
		}
	}
	afficherFormulaire(w, r, d, "baie-vue", b.Nom, s, func(t fiche.TeteSite) any {
		t.Onglet = "racks"
		x.Tete = t
		return x
	}, erreur)
}

func baieDeLaRequete(w http.ResponseWriter, r *http.Request, d *app.Deps) (site, Baie, bool) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return s, Baie{}, false
	}
	b, err := lireBaie(r.Context(), d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return s, b, false
	}
	return s, b, true
}

// baieVue serves a rack's page: front view, occupancy, photos.
func baieVue(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	afficherBaieVue(w, r, d, s, b, r.URL.Query().Get("u"), nil)
}

// plage reads the units requested: "from u to a", in either direction,
// an empty a meaning a single unit; returns the bottom unit and the
// height, 0 and 0 if the input cannot be read. Without an a field, the
// old u + height form is still read.
func plage(r *http.Request) (position, hauteur int) {
	u := entier(r.PostFormValue("u"))
	if _, ok := r.PostForm["a"]; !ok {
		if hauteur = entier(r.PostFormValue("hauteur")); hauteur == 0 {
			hauteur = 1
		}
		return u, hauteur
	}
	a := u
	if s := strings.TrimSpace(r.PostFormValue("a")); s != "" {
		a = entier(s)
	}
	if u < 1 || a < 1 {
		return 0, 0
	}
	return min(u, a), max(u, a) - min(u, a) + 1
}

func baiePlacer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	equipement, _ := strconv.ParseInt(r.PostFormValue("equipement"), 10, 64)
	position, hauteur := plage(r)
	err := placer(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, equipement, position, hauteur)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherBaieVue(w, r, d, s, b, r.PostFormValue("u"), err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(b.ID, 10), http.StatusSeeOther)
	}
}

// suiteBaie answers a write from a rack's view: the page with the input
// error, otherwise back to the rack.
func suiteBaie(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, b Baie, err error) {
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherBaieVue(w, r, d, s, b, r.PostFormValue("u"), err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(b.ID, 10), http.StatusSeeOther)
	}
}

// baieNoter saves a rack's location and note from its view.
func baieNoter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	b.Emplacement, b.Note = r.PostFormValue("emplacement"), r.PostFormValue("note")
	_, err := ecrireBaie(r.Context(), d, app.UtilisateurDe(r.Context()), s, b)
	if errors.As(err, new(ErrSaisie)) {
		afficherBaieVue(w, r, d, s, b, "", err)
		return
	}
	suiteBaie(w, r, d, s, b, err)
}

// modesBaie: what a rack's add window does.
var modesBaie = []string{"place", "add", "reserve"}

// choixBaie is a device offered for placement: Label, what is typed;
// Aide, its other addresses, for searching.
type choixBaie struct {
	ID          int64
	Label, Aide string
}

// choixDeBaie returns the devices to offer in the rack: rackable, not
// already in it. The label is the name followed by the address; two
// equal labels are told apart by the sheet number.
func choixDeBaie(l []Equipement, baieID int64) []choixBaie {
	var choix []choixBaie
	vus := map[string]int{}
	for _, e := range l {
		if !e.Rackable() || e.BaieID == baieID {
			continue
		}
		c := choixBaie{ID: e.ID, Label: e.Nom}
		if e.Adresse != "" {
			c.Label += " · " + e.Adresse
		}
		var autres []string
		for _, a := range e.Autres() {
			autres = append(autres, a.Adresse)
		}
		if e.Baie != "" {
			autres = append(autres, e.Baie)
		}
		c.Aide = strings.Join(autres, " ")
		vus[strings.ToLower(c.Label)]++
		choix = append(choix, c)
	}
	for k := range choix {
		if vus[strings.ToLower(choix[k].Label)] > 1 {
			choix[k].Label += " #" + strconv.FormatInt(choix[k].ID, 10)
		}
	}
	return choix
}

// baieMettre receives the add window: according to mode, places a device
// of the site (choix: its label), creates one, or reserves a space.
func baieMettre(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	switch r.PostFormValue("mode") {
	case "add":
		baieAjouter(w, r, d)
	case "reserve":
		baieReserver(w, r, d)
	default:
		s, b, ok := baieDeLaRequete(w, r, d)
		if !ok {
			return
		}
		l, err := Equipements(r.Context(), d, s.ID)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		saisie := strings.TrimSpace(r.PostFormValue("choix"))
		r.PostForm.Set("mode", "place")
		r.PostForm.Del("equipement")
		for _, c := range choixDeBaie(l, b.ID) {
			if strings.EqualFold(c.Label, saisie) {
				r.PostForm.Set("equipement", strconv.FormatInt(c.ID, 10))
				break
			}
		}
		baiePlacer(w, r, d)
	}
}

// baieAjouter creates a device (name, type) directly in the rack.
func baieAjouter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	choix := r.PostFormValue("type")
	var err error = ErrSaisie{"sitedoc.error.type"}
	if slices.Contains(TypesBaie, choix) {
		typ, support := TypeEtSupport(choix)
		position, hauteur := plage(r)
		err = creerDansBaie(r.Context(), d, app.UtilisateurDe(r.Context()), s, b,
			Equipement{SiteID: s.ID, Nom: r.PostFormValue("nom"), Type: typ, Support: support, Variante: VarianteDuChoix(choix)}, position, hauteur)
	}
	suiteBaie(w, r, d, s, b, err)
}

// baieDeplacer moves an element of the rack to another unit
// (drag-and-drop): quoi is "r" for a reserved space, u is the new bottom
// unit.
func baieDeplacer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	err := deplacer(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, r.PostFormValue("quoi") == "r", id, entier(r.PostFormValue("u")))
	if errors.As(err, new(ErrSaisie)) {
		// The page is displayed again without prefilling the placement fields.
		afficherBaieVue(w, r, d, s, b, "", err)
		return
	}
	suiteBaie(w, r, d, s, b, err)
}

func baieSortir(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	equipement, _ := strconv.ParseInt(r.PathValue("eid"), 10, 64)
	if err := sortir(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, equipement); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(b.ID, 10), http.StatusSeeOther)
}

func baieReserver(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	position, hauteur := plage(r)
	err := reserverEspace(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, r.PostFormValue("libelle"), position, hauteur)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherBaieVue(w, r, d, s, b, r.PostFormValue("u"), err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(b.ID, 10), http.StatusSeeOther)
	}
}

func baieLiberer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("rid"), 10, 64)
	if err := libererEspace(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, id); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(b.ID, 10), http.StatusSeeOther)
}

func photoAjouter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, PhotoMax+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		afficherBaieVue(w, r, d, s, b, "", ErrPhoto)
		return
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			// End of the body without a photo, or body too big.
			afficherBaieVue(w, r, d, s, b, "", ErrPhoto)
			return
		}
		if part.FormName() != "photo" {
			continue
		}
		err = ajouterPhoto(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, part)
		var saisie ErrSaisie
		var trop *http.MaxBytesError
		switch {
		case errors.As(err, &saisie):
			afficherBaieVue(w, r, d, s, b, "", err)
		case errors.As(err, &trop):
			afficherBaieVue(w, r, d, s, b, "", ErrPhoto)
		case err != nil:
			echec(w, r, err)
		default:
			http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(b.ID, 10), http.StatusSeeOther)
		}
		return
	}
}

func photoVoir(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	_, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	p, corps, err := ouvrirPhoto(r.Context(), d, b.ID, id)
	if err != nil {
		echec(w, r, err)
		return
	}
	defer corps.Close()
	w.Header().Set("Content-Type", p.Type)
	w.Header().Set("Content-Length", strconv.FormatInt(p.Taille, 10))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	io.Copy(w, corps)
}

func photoRetirer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	if err := retirerPhoto(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, id); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.CheminBaies()+"/"+strconv.FormatInt(b.ID, 10), http.StatusSeeOther)
}
