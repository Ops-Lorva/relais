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
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Onglets de la liste : les scripts du hub, puis ceux des sources.
const (
	ongletMes     = "mine"
	ongletSources = "sources"
)

// ligne est un script de la liste : un script de l'utilisateur, ou un
// élément de source (Element vrai, ID de l'élément, sans état).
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
	Lien                             string // fiche, avec l'état de retour
	Cache                            bool   // hors du nœud ou de la recherche
}

// Onglet rend l'onglet du script.
func (l ligne) Onglet() string {
	if l.Element {
		return ongletSources
	}
	return ongletMes
}

// Resume rend le début de la description.
func (l ligne) Resume() string {
	d, _, _ := strings.Cut(l.Description, "\n")
	if utf8.RuneCountInString(d) <= 90 {
		return d
	}
	return strings.TrimSpace(string([]rune(d)[:89])) + "…"
}

// completer lit le manifeste de la ligne et prépare sa recherche.
func (l *ligne) completer(manifeste string) {
	if m, err := LireManifeste([]byte(manifeste)); err == nil {
		l.Description, l.Compatibilite = strings.TrimSpace(m.Description), m.Compatibilite.String()
		if l.Element {
			l.Public, l.Besoin = m.Public, strings.Join(m.Besoin, ", ")
		}
	}
	l.Texte = replier(strings.Join([]string{l.Nom, l.Slug, l.Description, l.Compatibilite}, " "))
}

// replier rend s en minuscules et sans accents, pour la recherche.
func replier(s string) string { return sansAccent.Replace(strings.ToLower(s)) }

// etat est ce que la liste transmet à la fiche pour son retour : la
// recherche, sa portée et l'affichage des retirés.
type etat struct {
	Q                string
	Partout, Retires bool
}

func lireEtat(r *http.Request) etat {
	q := r.URL.Query()
	return etat{Q: strings.TrimSpace(q.Get("q")), Partout: q.Get("all") == "1", Retires: q.Get("retired") == "1"}
}

// parametres rend l'état en paramètres d'adresse, chacun précédé de &.
func (e etat) parametres() string {
	var b strings.Builder
	if e.Q != "" {
		b.WriteString("&q=" + url.QueryEscape(e.Q))
	}
	if e.Partout {
		b.WriteString("&all=1")
	}
	if e.Retires {
		b.WriteString("&retired=1")
	}
	return b.String()
}

// lienListe rend l'adresse de la liste sur un nœud, avec l'état e.
func lienListe(onglet string, source int64, chemin string, e etat) string {
	l := "/scripts?tab=" + onglet
	if source != 0 {
		l += "&source=" + strconv.FormatInt(source, 10)
	}
	if chemin != "" {
		l += "&path=" + url.QueryEscape(chemin)
	}
	return l + e.parametres()
}

// lienFiche rend l'adresse de la fiche du script, avec l'état e.
func lienFiche(l ligne, e etat) string {
	f := "/scripts/" + strconv.FormatInt(l.ID, 10)
	if l.Element {
		f = "/scripts/sources/" + strconv.FormatInt(l.ID, 10)
	}
	if p := e.parametres(); p != "" {
		f += "?" + p[1:]
	}
	return f
}

// miette est un élément d'un fil d'Ariane.
type miette struct{ Nom, Lien string }

// fil rend les miettes d'un emplacement sous son onglet : la source s'il
// y en a une, puis chaque niveau de dossier.
func fil(onglet string, source int64, nomSource, dossier string, e etat) []miette {
	var f []miette
	if source != 0 {
		f = append(f, miette{nomSource, lienListe(onglet, source, "", e)})
	}
	if dossier != "" {
		segments := strings.Split(dossier, "/")
		for i, s := range segments {
			f = append(f, miette{s, lienListe(onglet, source, strings.Join(segments[:i+1], "/"), e)})
		}
	}
	return f
}

// noeud est une entrée de l'arbre : une racine (« Mes scripts » ou une
// source) ou un dossier. Compte inclut les sous-dossiers.
type noeud struct {
	Nom, Lien       string
	Compte          int
	Courant, Ouvert bool
	Enfants         []*noeud
}

// dossiers rend l'arbre des dossiers des lignes ; courant est le chemin
// sélectionné sous cette racine, vide sinon.
func dossiers(lignes []ligne, lien func(chemin string) string, courant string) []*noeud {
	var racines []*noeud
	parChemin := map[string]*noeud{}
	for _, l := range lignes {
		if l.Dossier == "" {
			continue
		}
		segments := strings.Split(l.Dossier, "/")
		var parent *noeud
		for i, s := range segments {
			chemin := strings.Join(segments[:i+1], "/")
			n := parChemin[chemin]
			if n == nil {
				n = &noeud{Nom: s, Lien: lien(chemin), Courant: chemin == courant,
					Ouvert: chemin == courant || strings.HasPrefix(courant, chemin+"/")}
				parChemin[chemin] = n
				if parent == nil {
					racines = append(racines, n)
				} else {
					parent.Enfants = append(parent.Enfants, n)
				}
			}
			n.Compte++
			parent = n
		}
	}
	var trier func([]*noeud)
	trier = func(n []*noeud) {
		slices.SortFunc(n, func(a, b *noeud) int { return cmp.Compare(strings.ToLower(a.Nom), strings.ToLower(b.Nom)) })
		for _, x := range n {
			trier(x.Enfants)
		}
	}
	trier(racines)
	return racines
}

// vueListe est la donnée de la page liste.
type vueListe struct {
	Onglet                   string
	LienMes, LienSources     string
	CompteMes, CompteSources int
	Arbre                    []*noeud
	Fil                      []miette // nœud courant
	Lignes                   []ligne  // tous les scripts ; Cache hors de la vue
	Visibles                 int
	Etat                     etat
	SourceID                 int64  // nœud courant
	Chemin                   string // nœud courant
	ARetirer                 bool   // il existe des scripts retirés
	LienRetires              string // bascule de l'affichage des retirés
}

// contient dit si le nœud courant contient l.
func (v *vueListe) contient(l ligne) bool {
	if l.Onglet() != v.Onglet || l.Element && l.SourceID != v.SourceID {
		return false
	}
	return v.Chemin == "" || l.Dossier == v.Chemin || strings.HasPrefix(l.Dossier, v.Chemin+"/")
}

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	e := lireEtat(r)
	mes, err := mesScripts(r.Context(), d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	src, err := scriptsDesSources(r.Context(), d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v := vueListe{Etat: e, CompteSources: len(src)}
	var lignes []ligne
	for _, l := range mes {
		v.ARetirer = v.ARetirer || l.Retire
		if !l.Retire || e.Retires {
			lignes = append(lignes, l)
		}
	}
	v.CompteMes = len(lignes)
	mes, lignes = lignes, append(lignes, src...)

	// Nœud courant : par défaut « Mes scripts » s'il en contient, sinon la
	// première source.
	q := r.URL.Query()
	v.Onglet = q.Get("tab")
	if v.Onglet != ongletMes && v.Onglet != ongletSources {
		v.Onglet = ongletMes
		if v.CompteMes == 0 && len(src) > 0 {
			v.Onglet = ongletSources
		}
	}
	v.Chemin = strings.Trim(q.Get("path"), "/")
	var parSource [][]ligne // lignes de chaque source, dans l'ordre
	for _, l := range src {
		if n := len(parSource); n == 0 || parSource[n-1][0].SourceID != l.SourceID {
			parSource = append(parSource, nil)
		}
		parSource[len(parSource)-1] = append(parSource[len(parSource)-1], l)
	}
	nomSource := ""
	if v.Onglet == ongletSources {
		id, _ := strconv.ParseInt(q.Get("source"), 10, 64)
		i := slices.IndexFunc(parSource, func(s []ligne) bool { return s[0].SourceID == id })
		if i < 0 && len(parSource) > 0 {
			i, v.Chemin = 0, ""
		}
		if i >= 0 {
			v.SourceID, nomSource = parSource[i][0].SourceID, parSource[i][0].Source
		}
	}

	// Arbre de l'onglet courant ; ses liens ne gardent que les retirés.
	ea := etat{Retires: e.Retires}
	v.LienMes, v.LienSources = lienListe(ongletMes, 0, "", ea), lienListe(ongletSources, 0, "", ea)
	if v.Onglet == ongletMes {
		v.Arbre = []*noeud{{Nom: i18n.TC(r.Context(), "scripts.sources.mine"), Lien: v.LienMes, Compte: v.CompteMes,
			Courant: v.Chemin == "", Ouvert: true,
			Enfants: dossiers(mes, func(c string) string { return lienListe(ongletMes, 0, c, ea) }, v.Chemin)}}
		v.Fil = append([]miette{{i18n.TC(r.Context(), "scripts.sources.mine"), v.LienMes}}, fil(ongletMes, 0, "", v.Chemin, ea)...)
		bascule := ea
		bascule.Retires = !e.Retires
		v.LienRetires = lienListe(ongletMes, 0, v.Chemin, bascule)
	} else {
		for _, s := range parSource {
			id, courant := s[0].SourceID, ""
			if id == v.SourceID {
				courant = v.Chemin
			}
			v.Arbre = append(v.Arbre, &noeud{Nom: s[0].Source, Lien: lienListe(ongletSources, id, "", ea), Compte: len(s),
				Courant: id == v.SourceID && v.Chemin == "", Ouvert: id == v.SourceID,
				Enfants: dossiers(s, func(c string) string { return lienListe(ongletSources, id, c, ea) }, courant)})
		}
		v.Fil = fil(ongletSources, v.SourceID, nomSource, v.Chemin, ea)
	}

	// Avec une recherche : l'onglet courant, ou partout ; sinon le nœud.
	mots := strings.Fields(replier(e.Q))
	for i := range lignes {
		l := &lignes[i]
		vu := v.contient(*l)
		if len(mots) > 0 {
			vu = (e.Partout || l.Onglet() == v.Onglet) && !slices.ContainsFunc(mots, func(m string) bool { return !strings.Contains(l.Texte, m) })
		}
		l.Cache, l.Lien = !vu, lienFiche(*l, e)
		if vu {
			v.Visibles++
		}
	}
	v.Lignes = lignes
	ui.Afficher(w, r, pages, "liste", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "scripts.title"), Nav: "scripts", Donnees: v, Message: message})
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
		var manifeste string
		if err := rows.Scan(&l.ID, &l.Slug, &l.Nom, &l.Public, &l.Besoin, &l.Version, &l.Etat, &manifeste, &l.Dossier, &l.Copie, &l.Retire); err != nil {
			return nil, err
		}
		l.Besoin = strings.ReplaceAll(l.Besoin, ",", ", ")
		l.completer(manifeste)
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
