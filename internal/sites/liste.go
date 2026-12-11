package sites

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// parPage bounds the list of sites displayed at once.
const parPage = 100

// lien is a group of a row of the list.
type lien struct {
	ID  int64
	Nom string
}

// ligneListe is a row of the list of sites.
type ligneListe struct {
	ID                          int64
	Nom                         string
	Groupes                     []lien
	Boitiers, EnLigne, Fichiers int
}

// vueListe is the data of the liste template.
type vueListe struct {
	Admin   bool
	Q       string
	Onglets []ui.Onglet
	Lignes  []ligneListe
	// Precedente, Suivante: addresses of the neighbouring pages ("" if none).
	Precedente, Suivante string
	Sel                  *panneauSite
	ARanger              []identifiants.Identifiant
	// Sites: names offered to file a credential (À ranger card).
	Sites []string
}

// panneauSite is a site's side panel (?sel=).
type panneauSite struct {
	ID       int64
	Nom      string
	Boitiers []boitierApercu
	Fichiers []fichierRecent
}

type fichierRecent struct {
	Nom      string
	AjouteLe int64
}

// ongletsSites returns the Sites · Groupes tabs (Groupes: admin).
func ongletsSites(ctx context.Context, d *app.Deps, u *app.Utilisateur, actif string) ([]ui.Onglet, error) {
	filtre, args := filtreSites(u)
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites s WHERE `+filtre, args...).Scan(&n); err != nil {
		return nil, err
	}
	o := []ui.Onglet{{Libelle: i18n.TC(ctx, "sites.list.title"), URL: "/sites", Compte: strconv.Itoa(n), On: actif == "sites"}}
	if u.Peut(droits.SitesGerer) {
		var g int
		if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM groupes_en_cours`).Scan(&g); err != nil {
			return nil, err
		}
		o = append(o, ui.Onglet{Libelle: i18n.TC(ctx, "sites.groups.title"), URL: "/sites/groups", Compte: strconv.Itoa(g), On: actif == "groups"})
	}
	return o, nil
}

// plier makes s comparable case-insensitively.
func plier(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	if u.IsClient() {
		listeClient(w, r, d, u)
		return
	}
	v := vueListe{Admin: u.Peut(droits.SitesGerer), Q: strings.TrimSpace(r.URL.Query().Get("q"))}
	if len(v.Q) > 100 {
		v.Q = v.Q[:100]
	}
	var err error
	if v.Onglets, err = ongletsSites(ctx, d, u, "sites"); err != nil {
		erreurInterne(w, r, err)
		return
	}
	var tous []ligneListe
	index := map[int64]int{}
	vus, err := Visibles(ctx, d, u)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, s := range vus {
		index[s.ID] = len(tous)
		tous = append(tous, ligneListe{ID: s.ID, Nom: s.Nom})
	}
	// Groups, boxes and files: one query each, not one per site.
	if err := parcourir(ctx, d, `SELECT gs.site_id, g.id, g.nom FROM groupe_sites_en_cours gs JOIN groupes_en_cours g ON g.id = gs.groupe_id
		ORDER BY g.nom COLLATE NOCASE, g.id`, nil, func(rows *sql.Rows) error {
		var s int64
		var g lien
		if err := rows.Scan(&s, &g.ID, &g.Nom); err != nil {
			return err
		}
		if i, ok := index[s]; ok {
			tous[i].Groupes = append(tous[i].Groupes, g)
		}
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := parcourir(ctx, d, `SELECT id, site_id FROM boitiers WHERE site_id IS NOT NULL AND revoque_le IS NULL`, nil, func(rows *sql.Rows) error {
		var b, s int64
		if err := rows.Scan(&b, &s); err != nil {
			return err
		}
		if i, ok := index[s]; ok {
			tous[i].Boitiers++
			if d.Agents.EnLigne(b) {
				tous[i].EnLigne++
			}
		}
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := parcourir(ctx, d, `SELECT o.site_id, COUNT(*) FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id
		WHERE o.site_id IS NOT NULL GROUP BY o.site_id`, nil, func(rows *sql.Rows) error {
		var s int64
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return err
		}
		if i, ok := index[s]; ok {
			tous[i].Fichiers = n
		}
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	q := plier(v.Q)
	var trouves []ligneListe
	for _, l := range tous {
		ok := q == "" || strings.Contains(plier(l.Nom), q)
		for _, g := range l.Groupes {
			ok = ok || (v.Admin && strings.Contains(plier(g.Nom), q))
		}
		if ok {
			trouves = append(trouves, l)
		}
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(1, min(page, (len(trouves)+parPage-1)/parPage))
	debut := (page - 1) * parPage
	v.Lignes = trouves[min(debut, len(trouves)):min(debut+parPage, len(trouves))]
	if page > 1 {
		v.Precedente = pageListe(v.Q, page-1)
	}
	if debut+parPage < len(trouves) {
		v.Suivante = pageListe(v.Q, page+1)
	}
	if sel, err := strconv.ParseInt(r.URL.Query().Get("sel"), 10, 64); err == nil {
		if i, ok := index[sel]; ok && auth.PeutVoirSite(u, &sel) {
			if v.Sel, err = lirePanneau(ctx, d, tous[i]); err != nil {
				erreurInterne(w, r, err)
				return
			}
		}
	}
	if v.Admin {
		if v.ARanger, err = identifiants.ARanger(ctx, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
		if len(v.ARanger) > 0 {
			for _, l := range tous {
				v.Sites = append(v.Sites, l.Nom)
			}
		}
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "sites.list.title"), Nav: "sites", Donnees: v})
}

// listeClient serves GET /sites to a client account: its granted sites,
// by name, each leading to its documentation; nothing else.
func listeClient(w http.ResponseWriter, r *http.Request, d *app.Deps, u *app.Utilisateur) {
	ctx := r.Context()
	var l []lien
	if len(u.ClientSites) > 0 {
		args := make([]any, len(u.ClientSites))
		for i, s := range u.ClientSites {
			args[i] = s
		}
		if err := parcourir(ctx, d, `SELECT id, nom FROM sites WHERE id IN (?`+strings.Repeat(", ?", len(args)-1)+`) ORDER BY nom COLLATE NOCASE, id`,
			args, func(rows *sql.Rows) error {
				var s lien
				if err := rows.Scan(&s.ID, &s.Nom); err != nil {
					return err
				}
				l = append(l, s)
				return nil
			}); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, gabarits, "liste-client", ui.Page{Titre: i18n.TC(ctx, "sites.list.title"), Nav: "sites", Donnees: l})
}

// pageListe returns the address of page n of the list for search q.
func pageListe(q string, n int) string {
	a := "/sites?page=" + strconv.Itoa(n)
	if q != "" {
		a += "&q=" + url.QueryEscape(q)
	}
	return a
}

// lirePanneau reads the panel of site l: boxes and latest files.
func lirePanneau(ctx context.Context, d *app.Deps, l ligneListe) (*panneauSite, error) {
	p := &panneauSite{ID: l.ID, Nom: l.Nom}
	if err := parcourir(ctx, d, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom`, []any{l.ID}, func(rows *sql.Rows) error {
		var b boitierApercu
		if err := rows.Scan(&b.ID, &b.Nom); err != nil {
			return err
		}
		b.EnLigne = d.Agents.EnLigne(b.ID)
		p.Boitiers = append(p.Boitiers, b)
		return nil
	}); err != nil {
		return nil, err
	}
	for i := range p.Boitiers {
		var err error
		if p.Boitiers[i].Consoles, err = consolesDe(ctx, d, p.Boitiers[i].BoitierSite); err != nil {
			return nil, err
		}
	}
	err := parcourir(ctx, d, `SELECT f.nom, IFNULL(f.ajoute_le, 0) FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id
		WHERE o.site_id = ? ORDER BY f.ajoute_le DESC, f.id DESC LIMIT 3`, []any{l.ID}, func(rows *sql.Rows) error {
		var f fichierRecent
		if err := rows.Scan(&f.Nom, &f.AjouteLe); err != nil {
			return err
		}
		p.Fichiers = append(p.Fichiers, f)
		return nil
	})
	return p, err
}
