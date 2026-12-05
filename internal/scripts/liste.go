package scripts

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Racines de l'arbre du catalogue (paramètre o) : tout, les scripts du
// hub, ou l'identifiant d'une source.
const (
	racineTout = ""
	racineMes  = "mine"
)

// Filtres de public (paramètre p).
const (
	filtreClient     = "client"
	filtreTechnicien = "technicien"
	filtrePublies    = "publies"
)

// ligne est un script du catalogue : un script du hub, ou un élément de
// source (Element vrai, ID de l'élément, sans état).
type ligne struct {
	ID                                 int64
	Nom, Public, Besoin, Version, Etat string
	Dossier                            string
	Copie                              string // source d'une copie
	Retire                             bool
	Element                            bool

	Slug, Description, Compatibilite string
	SourceID                         int64  // source d'un élément
	Source                           string // nom de la source d'un élément
	Texte                            string // texte cherché, replié
	Cache                            bool   // hors de la recherche
	Manifeste                        manifeste.Manifeste
}

// Sel rend la valeur du paramètre sel qui ouvre le panneau de la ligne :
// « m<id> » pour un script du hub, « e<id> » pour un élément de source.
func (l ligne) Sel() string {
	if l.Element {
		return "e" + strconv.FormatInt(l.ID, 10)
	}
	return "m" + strconv.FormatInt(l.ID, 10)
}

// Lien rend l'adresse de la fiche du script.
func (l ligne) Lien() string {
	if l.Element {
		return "/scripts/sources/" + strconv.FormatInt(l.ID, 10)
	}
	return "/scripts/" + strconv.FormatInt(l.ID, 10)
}

// Origine rend l'emplacement du script : « Mes scripts » ou la source,
// suivis du dossier.
func (l ligne) Origine(langue string) string {
	o := i18n.T(langue, "scripts.sources.mine")
	if l.Element {
		o = l.Source
	}
	if l.Dossier != "" {
		o += " › " + l.Dossier
	}
	return o
}

// Publie dit si le script du hub est signé, publié et non retiré.
func (l ligne) Publie() bool { return !l.Element && !l.Retire && l.Etat == "publie" }

// Resume rend le début de la description.
func (l ligne) Resume() string {
	d, _, _ := strings.Cut(l.Description, "\n")
	if utf8.RuneCountInString(d) <= 90 {
		return d
	}
	return strings.TrimSpace(string([]rune(d)[:89])) + "…"
}

// completer lit le manifeste de la ligne et prépare sa recherche.
func (l *ligne) completer(brut string) {
	if m, err := LireManifeste([]byte(brut)); err == nil {
		l.Manifeste = m
		l.Description, l.Compatibilite = strings.TrimSpace(m.Description), m.Compatibilite.String()
		if l.Element {
			l.Public, l.Besoin = m.Public, strings.Join(m.Besoin, ", ")
		}
	}
	l.Texte = replier(strings.Join([]string{l.Nom, l.Slug, l.Description, l.Compatibilite}, " "))
}

// replier rend s en minuscules et sans accents, pour la recherche.
func replier(s string) string { return sansAccent.Replace(strings.ToLower(s)) }

// emplacement est un nœud de l'arbre : une racine (o) et un dossier.
type emplacement struct {
	Racine, Chemin string
}

func lireEmplacement(q url.Values) emplacement {
	return emplacement{Racine: q.Get("o"), Chemin: strings.Trim(q.Get("path"), "/")}
}

// lien rend l'adresse de la liste sur le nœud, en gardant les retirés.
func (e emplacement) lien(retires bool) string {
	v := url.Values{}
	if e.Racine != racineTout {
		v.Set("o", e.Racine)
	}
	if e.Chemin != "" {
		v.Set("path", e.Chemin)
	}
	if retires {
		v.Set("retired", "1")
	}
	if s := v.Encode(); s != "" {
		return "/scripts?" + s
	}
	return "/scripts"
}

// racineDe rend la racine de la ligne dans l'arbre.
func racineDe(l ligne) string {
	if l.Element {
		return strconv.FormatInt(l.SourceID, 10)
	}
	return racineMes
}

// contient dit si le nœud contient l.
func (e emplacement) contient(l ligne) bool {
	if e.Racine == racineTout {
		return true
	}
	if racineDe(l) != e.Racine {
		return false
	}
	return e.Chemin == "" || l.Dossier == e.Chemin || strings.HasPrefix(l.Dossier, e.Chemin+"/")
}

// noeud est une entrée de l'arbre, à plat : Niveau 0 pour une racine, 1
// à 3 pour les dossiers (au-delà, 3). Compte inclut les sous-dossiers.
type noeud struct {
	Nom, Lien string
	Compte    int
	Niveau    int
	Courant   bool
}

// arbre rend les nœuds d'une racine : la racine, puis ses dossiers en
// profondeur d'abord, par nom.
func arbre(nom string, racine string, lignes []ligne, courant emplacement, retires bool) []noeud {
	type dossier struct {
		compte  int
		enfants map[string]*dossier
	}
	tete := &dossier{enfants: map[string]*dossier{}}
	for _, l := range lignes {
		tete.compte++
		n := tete
		if l.Dossier == "" {
			continue
		}
		for _, s := range strings.Split(l.Dossier, "/") {
			e := n.enfants[s]
			if e == nil {
				e = &dossier{enfants: map[string]*dossier{}}
				n.enfants[s] = e
			}
			e.compte++
			n = e
		}
	}
	e := emplacement{Racine: racine}
	l := []noeud{{Nom: nom, Lien: e.lien(retires), Compte: tete.compte, Courant: courant == e}}
	var parcourir func(n *dossier, chemin string, niveau int)
	parcourir = func(n *dossier, chemin string, niveau int) {
		noms := make([]string, 0, len(n.enfants))
		for k := range n.enfants {
			noms = append(noms, k)
		}
		slices.SortFunc(noms, func(a, b string) int { return cmp.Compare(strings.ToLower(a), strings.ToLower(b)) })
		for _, k := range noms {
			c := k
			if chemin != "" {
				c = chemin + "/" + k
			}
			e := emplacement{Racine: racine, Chemin: c}
			l = append(l, noeud{Nom: k, Lien: e.lien(retires), Compte: n.enfants[k].compte, Niveau: min(niveau, 3), Courant: courant == e})
			parcourir(n.enfants[k], c, niveau+1)
		}
	}
	parcourir(tete, "", 1)
	return l
}

// boitierLancer est un boîtier proposé par « Lancer sur ».
type boitierLancer struct {
	ID        int64
	Nom, Site string
}

// lancerSur est la donnée du gabarit lancer-sur : le script et les
// boîtiers où le lancer maintenant.
type lancerSur struct {
	ID       int64
	Boitiers []boitierLancer
}

// panneau est le panneau latéral d'un script (?sel=). Lancer : nil si le
// script ne se lance pas (élément de source, non signé, retiré).
type panneau struct {
	Script ligne
	Fermer string
	Lancer *lancerSur
}

// vueListe est la donnée de la page liste.
type vueListe struct {
	Onglets     []ui.Onglet
	Arbre       []noeud
	Puces       []ui.Puce
	Lignes      []ligne
	Visibles    int
	Q           string
	Ici         emplacement
	Public      string
	Retires     bool
	ARetirer    bool   // il existe des scripts retirés
	LienRetires string // bascule de l'affichage des retirés
	Sel         *panneau
}

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	ctx := r.Context()
	q := r.URL.Query()
	u := app.UtilisateurDe(ctx)
	v := vueListe{Q: strings.TrimSpace(q.Get("q")), Ici: lireEmplacement(q), Retires: q.Get("retired") == "1"}
	if len(v.Q) > 100 {
		v.Q = v.Q[:100]
	}
	mes, err := mesScripts(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	src, err := scriptsDesSources(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var gardes []ligne
	for _, l := range mes {
		v.ARetirer = v.ARetirer || l.Retire
		if !l.Retire || v.Retires {
			gardes = append(gardes, l)
		}
	}
	tous := append(gardes, src...)

	// Arbre : Tout, Mes scripts, puis chaque source active.
	langue := i18n.LangueDe(ctx)
	v.Arbre = []noeud{{Nom: i18n.T(langue, "scripts.tree.all"), Lien: emplacement{}.lien(v.Retires), Compte: len(tous), Courant: v.Ici == emplacement{}}}
	v.Arbre = append(v.Arbre, arbre(i18n.T(langue, "scripts.sources.mine"), racineMes, gardes, v.Ici, v.Retires)...)
	for debut := 0; debut < len(src); {
		fin := debut
		for fin < len(src) && src[fin].SourceID == src[debut].SourceID {
			fin++
		}
		v.Arbre = append(v.Arbre, arbre(src[debut].Source, strconv.FormatInt(src[debut].SourceID, 10), src[debut:fin], v.Ici, v.Retires)...)
		debut = fin
	}
	if !slices.ContainsFunc(v.Arbre, func(n noeud) bool { return n.Courant }) {
		v.Ici = emplacement{}
		v.Arbre[0].Courant = true
	}

	// Puces de public, comptées dans le nœud courant.
	v.Public = q.Get("p")
	if v.Public != filtreClient && v.Public != filtreTechnicien && v.Public != filtrePublies {
		v.Public = ""
	}
	garde := func(l ligne, p string) bool {
		switch p {
		case filtreClient, filtreTechnicien:
			return l.Public == p
		case filtrePublies:
			return l.Publie()
		}
		return true
	}
	var dansNoeud []ligne
	for _, l := range tous {
		if v.Ici.contient(l) {
			dansNoeud = append(dansNoeud, l)
		}
	}
	for _, p := range []struct{ valeur, cle string }{
		{"", "scripts.filter.all"}, {filtreClient, "scripts.audience.client"}, {filtreTechnicien, "scripts.audience.technician"}, {filtrePublies, "scripts.filter.published"},
	} {
		n := 0
		for _, l := range dansNoeud {
			if garde(l, p.valeur) {
				n++
			}
		}
		lien, _ := ui.Avec(r.URL, "p", p.valeur, "sel", "")
		v.Puces = append(v.Puces, ui.Puce{Libelle: i18n.T(langue, p.cle), URL: lien, Compte: n, On: p.valeur == v.Public})
	}

	// Lignes du nœud et du public ; la recherche cache sans retirer, le
	// filtre instantané (scripts-liste.js) refait le même tri.
	mots := strings.Fields(replier(v.Q))
	for _, l := range dansNoeud {
		if !garde(l, v.Public) {
			continue
		}
		l.Cache = slices.ContainsFunc(mots, func(m string) bool { return !strings.Contains(l.Texte, m) })
		if !l.Cache {
			v.Visibles++
		}
		v.Lignes = append(v.Lignes, l)
	}
	if v.ARetirer && (v.Ici.Racine == racineTout || v.Ici.Racine == racineMes) {
		bascule := url.Values{}
		for k, x := range q {
			if k != "retired" && k != "sel" && len(x) > 0 {
				bascule.Set(k, x[0])
			}
		}
		if !v.Retires {
			bascule.Set("retired", "1")
		}
		v.LienRetires = "/scripts"
		if s := bascule.Encode(); s != "" {
			v.LienRetires += "?" + s
		}
	}

	// Panneau du script ?sel= : un script de la liste seulement.
	if sel := q.Get("sel"); sel != "" {
		for _, l := range tous {
			if l.Sel() != sel {
				continue
			}
			p := &panneau{Script: l}
			p.Fermer, _ = ui.Avec(r.URL, "sel", "")
			if !l.Element && !l.Retire {
				if e, err := publication.Etat(ctx, d, l.ID); err == nil && e.Signe {
					p.Lancer = &lancerSur{ID: l.ID}
					if p.Lancer.Boitiers, err = boitiersEnLigne(ctx, d, u); err != nil {
						erreurInterne(w, r, err)
						return
					}
				}
			}
			v.Sel = p
			break
		}
	}
	if v.Onglets, err = fiche.OngletsScripts(ctx, d, u, fiche.OngletCatalogue); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, pages, "liste", ui.Page{Code: code, Titre: i18n.TC(ctx, "scripts.title"), Nav: "scripts", Refaite: true, Donnees: v, Message: message})
}

// boitiersEnLigne rend les boîtiers visibles par u, en ligne, dont
// l'agent sert les scripts : ceux que « Lancer sur » propose.
func boitiersEnLigne(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]boitierLancer, error) {
	l, err := fiche.BoitiersLancables(ctx, d, u)
	if err != nil {
		return nil, err
	}
	var b []boitierLancer
	for _, x := range l {
		b = append(b, boitierLancer{ID: x.ID, Nom: x.Nom, Site: x.Site})
	}
	return b, nil
}

// mesScripts rend les scripts du hub, retirés compris, par dossier puis nom.
func mesScripts(ctx context.Context, d *app.Deps) ([]ligne, error) {
	rows, err := d.DB.QueryContext(ctx,
		`SELECT s.id, s.slug, s.nom, s.public, s.besoin, s.version, s.etat, s.manifeste, s.dossier, IFNULL(so.nom, ''), s.retire_le IS NOT NULL
		 FROM scripts s
		 LEFT JOIN source_elements e ON e.id = s.source_element_id
		 LEFT JOIN sources so ON so.id = e.source_id
		 ORDER BY s.dossier, s.nom COLLATE NOCASE, s.importe_le DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lignes []ligne
	for rows.Next() {
		var l ligne
		var brut string
		if err := rows.Scan(&l.ID, &l.Slug, &l.Nom, &l.Public, &l.Besoin, &l.Version, &l.Etat, &brut, &l.Dossier, &l.Copie, &l.Retire); err != nil {
			return nil, err
		}
		l.Besoin = strings.ReplaceAll(l.Besoin, ",", ", ")
		l.completer(brut)
		lignes = append(lignes, l)
	}
	return lignes, rows.Err()
}

// scriptsDesSources rend les scripts des sources actives, source par
// source dans l'ordre des réglages, puis par dossier et nom.
func scriptsDesSources(ctx context.Context, d *app.Deps) ([]ligne, error) {
	rows, err := d.DB.QueryContext(ctx, requeteElements+` ORDER BY s.officielle DESC, s.nom, s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lignes []ligne
	ordre := map[int64]int{}
	for rows.Next() {
		e, err := scannerElement(rows)
		if err != nil {
			return nil, err
		}
		if _, ok := ordre[e.SourceID]; !ok {
			ordre[e.SourceID] = len(ordre)
		}
		l := ligne{ID: e.ID, Nom: e.Nom, Version: e.Version, Dossier: e.Dossier, Element: true,
			Slug: path.Base(e.Chemin), SourceID: e.SourceID, Source: e.Source}
		l.completer(e.Manifeste)
		lignes = append(lignes, l)
	}
	slices.SortStableFunc(lignes, func(a, b ligne) int {
		return cmp.Or(cmp.Compare(ordre[a.SourceID], ordre[b.SourceID]), cmp.Compare(a.Dossier, b.Dossier),
			cmp.Compare(strings.ToLower(a.Nom), strings.ToLower(b.Nom)))
	})
	return lignes, rows.Err()
}
