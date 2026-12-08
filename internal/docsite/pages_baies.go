package docsite

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// CheminBaies rend l'adresse de l'onglet Baies du site.
func (s site) CheminBaies() string { return "/sites/" + strconv.FormatInt(s.ID, 10) + "/racks" }

func baiesPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	l, err := Baies(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	t, err := tete(r, d, s)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	t.Onglet = "racks"
	ui.Afficher(w, r, gabarits, "baies", ui.Page{Titre: s.Nom, Nav: "sites", Donnees: struct {
		Tete  fiche.TeteSite
		Site  site
		Baies []Baie
	}{t, s, l}})
}

type baieDonnees struct {
	Tete fiche.TeteSite
	Site site
	Baie Baie
	// Hauteur : la saisie, telle quelle.
	Hauteur string
}

func afficherBaie(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, b Baie, hauteur string, erreur error) {
	titre := b.Nom
	if b.ID == 0 {
		titre = i18n.TC(r.Context(), "sitedoc.rack.new")
	}
	afficherFormulaire(w, r, d, "baie", titre, s, func(t fiche.TeteSite) any {
		t.Onglet = "racks"
		return baieDonnees{t, s, b, hauteur}
	}, erreur)
}

func baiePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	var b Baie
	hauteur := ""
	if id := objet(r); id != 0 {
		var err error
		if b, err = lireBaie(r.Context(), d, s.ID, id); err != nil {
			echec(w, r, err)
			return
		}
		hauteur = strconv.Itoa(b.Hauteur)
	}
	afficherBaie(w, r, d, s, b, hauteur, nil)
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
	id, err := ecrireBaie(r.Context(), d, app.UtilisateurDe(r.Context()), s, b)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherBaie(w, r, d, s, b, r.PostFormValue("hauteur"), err)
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

type serieDonnees struct {
	Tete fiche.TeteSite
	Site site
	// La saisie, telle quelle.
	Prefixe, Premier, Nombre, Hauteur, Emplacement string
}

func afficherSerie(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x serieDonnees, erreur error) {
	afficherFormulaire(w, r, d, "baies-serie", i18n.TC(r.Context(), "sitedoc.rack.batch"), s, func(t fiche.TeteSite) any {
		t.Onglet = "racks"
		x.Tete, x.Site = t, s
		return x
	}, erreur)
}

func seriePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	afficherSerie(w, r, d, s, serieDonnees{Premier: "1"}, nil)
}

func serieCreer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x := serieDonnees{Prefixe: r.PostFormValue("prefixe"), Premier: r.PostFormValue("premier"), Nombre: r.PostFormValue("nombre"),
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
		afficherSerie(w, r, d, s, x, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminBaies(), http.StatusSeeOther)
	}
}

// unite est une unité libre de la vue de face ; bloc un équipement placé.
// Ligne : la ligne de la grille, 1 en haut.
type unite struct{ U, Ligne int }

type blocBaie struct {
	Equipement
	Ligne int
}

// blocReserve est un espace réservé de la vue de face.
type blocReserve struct {
	Reserve
	Ligne int
}

type baieVueDonnees struct {
	Tete        fiche.TeteSite
	Site        site
	Baie        Baie
	Unites      []unite // toutes, du haut vers le bas
	Libres      []unite
	Blocs       []blocBaie
	Reserves    []blocReserve
	Equipements []Equipement // ceux du site, pour le placement
	Types       []string     // ce qui se crée depuis la baie
	Nom, Type   string       // la création en cours, à réafficher
	// Choix : les équipements proposés au placement ; Mode, Saisie,
	// Libelle : la saisie en cours de la fenêtre d'ajout ; Ouvert : elle
	// s'affiche (unité choisie, ajout demandé ou saisie refusée).
	Choix                 []choixBaie
	Modes                 []string
	Mode, Saisie, Libelle string
	Ouvert                bool
	Photos                []Photo
	// U, A : la plage préremplie du placement (de l'unité U à l'unité A).
	U, A  string
	Ecrit bool
}

func afficherBaieVue(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, b Baie, u string, erreur error) {
	ctx := r.Context()
	x := baieVueDonnees{Site: s, Baie: b, U: u, A: r.PostFormValue("a"), Ecrit: app.UtilisateurDe(ctx).Peut(droits.SiteDocumenter),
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
	}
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

// baieVue sert la page d'une baie : vue de face, charge, photos.
func baieVue(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	afficherBaieVue(w, r, d, s, b, r.URL.Query().Get("u"), nil)
}

// plage lit les unités demandées : « de u à a », dans un sens ou dans
// l'autre, a vide valant une seule unité ; rend l'unité du bas et la
// hauteur, 0 et 0 si la saisie ne se lit pas. Sans champ a, l'ancienne
// forme u + hauteur reste lue.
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

// suiteBaie répond à une écriture de la vue d'une baie : la page avec
// l'erreur de saisie, sinon le retour à la baie.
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

// baieNoter enregistre l'emplacement et la note d'une baie depuis sa vue.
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

// modesBaie : ce que fait la fenêtre d'ajout d'une baie.
var modesBaie = []string{"place", "add", "reserve"}

// choixBaie est un équipement proposé au placement : Label, ce qui se
// saisit ; Aide, ses autres adresses, pour la recherche.
type choixBaie struct {
	ID          int64
	Label, Aide string
}

// choixDeBaie rend les équipements à proposer dans la baie : rackables,
// pas déjà dedans. Le label est le nom suivi de l'adresse ; deux labels
// égaux sont distingués par le numéro de fiche.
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

// baieMettre reçoit la fenêtre d'ajout : selon mode, place un équipement
// du site (choix : son label), en crée un, ou réserve un espace.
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

// baieAjouter crée un équipement (nom, type) directement dans la baie.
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

// baieDeplacer change d'unité un élément de la baie (glisser-déposer) :
// quoi vaut « r » pour un espace réservé, u est la nouvelle unité du bas.
func baieDeplacer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, b, ok := baieDeLaRequete(w, r, d)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	err := deplacer(r.Context(), d, app.UtilisateurDe(r.Context()), s, b, r.PostFormValue("quoi") == "r", id, entier(r.PostFormValue("u")))
	if errors.As(err, new(ErrSaisie)) {
		// La page se réaffiche sans préremplir les champs de placement.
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
			// Fin du corps sans photo, ou corps trop gros.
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
