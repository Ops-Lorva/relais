package sites

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/groupes"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/selecteur"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// champSites préfixe les champs du sélecteur de sites d'un groupe.
const champSites = "sites"

// ligneGroupe est une ligne de la liste des groupes.
type ligneGroupe struct {
	groupes.Groupe
	Comptes []string
}

// vueGroupes est la donnée du gabarit groupes.
type vueGroupes struct {
	Onglets []ui.Onglet
	Lignes  []ligneGroupe
}

// compteGroupe est un compte à qui un groupe est accordé.
type compteGroupe struct {
	ID        int64
	Nom, Role string
	Actif     bool
}

// vueGroupe est la donnée du gabarit groupe : ID nul pour un nouveau
// groupe.
type vueGroupe struct {
	ID        int64
	Ancien    string // nom enregistré, pour le titre
	Nom       string
	Sites     int
	Selecteur selecteur.Selecteur
	Comptes   []compteGroupe
}

// routesSites aiguille GET et POST /sites/{id}/{x} : /sites/groups/{gid}
// (et /sites/groups/new) partagent leur forme avec les onglets d'un site,
// que le routeur ne sait pas départager. Les autres onglets (files,
// access) sont servis par fiche.go.
func routesSites(d *app.Deps) (get, post, retire http.HandlerFunc) {
	admin := func(h func(http.ResponseWriter, *http.Request, *app.Deps, int64)) http.HandlerFunc {
		return auth.Admin(func(w http.ResponseWriter, r *http.Request) {
			x := r.PathValue("x")
			if x == "new" && r.Method == http.MethodGet {
				h(w, r, d, 0)
				return
			}
			gid, err := strconv.ParseInt(x, 10, 64)
			if err != nil || gid <= 0 {
				groupeIntrouvable(w, r)
				return
			}
			h(w, r, d, gid)
		})
	}
	g, p, rt := admin(pageGroupe), admin(enregistrerGroupe), admin(archiverGroupe)
	get = func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "groups" {
			g(w, r)
			return
		}
		ongletSite(w, r, d)
	}
	post = func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "groups" {
			p(w, r)
			return
		}
		http.NotFound(w, r)
	}
	retire = func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "groups" && r.PathValue("y") == "retire" {
			rt(w, r)
			return
		}
		http.NotFound(w, r)
	}
	return get, post, retire
}

func groupeIntrouvable(w http.ResponseWriter, r *http.Request) {
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sites.error.not_found"))
}

func listeGroupes(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	var v vueGroupes
	var err error
	if v.Onglets, err = ongletsSites(ctx, d, app.UtilisateurDe(ctx), "groups"); err != nil {
		erreurInterne(w, r, err)
		return
	}
	l, err := groupes.Lister(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	index := map[int64]int{}
	for i, g := range l {
		index[g.ID] = i
		v.Lignes = append(v.Lignes, ligneGroupe{Groupe: g})
	}
	if err := parcourir(ctx, d, `SELECT c.groupe_id, u.nom FROM utilisateur_groupes_en_cours c JOIN utilisateurs u ON u.id = c.utilisateur_id
		ORDER BY u.nom COLLATE NOCASE`, nil, func(rows *sql.Rows) error {
		var g int64
		var nom string
		if err := rows.Scan(&g, &nom); err != nil {
			return err
		}
		if i, ok := index[g]; ok {
			v.Lignes[i].Comptes = append(v.Lignes[i].Comptes, nom)
		}
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "groupes", ui.Page{Titre: i18n.TC(ctx, "sites.groups.title"), Nav: "sites", Donnees: v, Refaite: true})
}

// lireGroupe rend le nom et les sites du groupe en cours gid.
func lireGroupe(r *http.Request, d *app.Deps, gid int64) (string, []int64, error) {
	var nom string
	err := d.DB.QueryRowContext(r.Context(), `SELECT nom FROM groupes_en_cours WHERE id = ?`, gid).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, groupes.ErrIntrouvable
	}
	if err != nil {
		return "", nil, err
	}
	sites, err := groupes.SitesDe(r.Context(), d, gid)
	return nom, sites, err
}

// afficherGroupe rend la fiche v avec la sélection sel (recherche q
// ouverte si ouvrir).
func afficherGroupe(w http.ResponseWriter, r *http.Request, d *app.Deps, v vueGroupe, sel selecteur.Selection, q string, ouvrir bool, code int, message string) {
	ctx := r.Context()
	var err error
	if v.Selecteur, err = selecteur.Construire(ctx, d, champSites, "s", sel); err == nil && ouvrir {
		err = v.Selecteur.Ouvrir(ctx, d, q)
	}
	if err == nil && v.ID != 0 {
		err = parcourir(ctx, d, `SELECT u.id, u.nom, u.role, u.actif FROM utilisateur_groupes_en_cours c JOIN utilisateurs u ON u.id = c.utilisateur_id
			WHERE c.groupe_id = ? ORDER BY u.nom COLLATE NOCASE`, []any{v.ID}, func(rows *sql.Rows) error {
			var c compteGroupe
			if err := rows.Scan(&c.ID, &c.Nom, &c.Role, &c.Actif); err != nil {
				return err
			}
			v.Comptes = append(v.Comptes, c)
			return nil
		})
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	titre := i18n.TC(ctx, "sites.groups.new")
	if v.ID != 0 {
		titre = v.Ancien
	}
	ui.Afficher(w, r, gabarits, "groupe", ui.Page{Titre: titre, Nav: "sites", Donnees: v, Message: message, Code: code, Refaite: true})
}

func pageGroupe(w http.ResponseWriter, r *http.Request, d *app.Deps, gid int64) {
	v := vueGroupe{ID: gid}
	var sel selecteur.Selection
	if gid != 0 {
		nom, sites, err := lireGroupe(r, d, gid)
		if errors.Is(err, groupes.ErrIntrouvable) {
			groupeIntrouvable(w, r)
			return
		}
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.Ancien, v.Nom, v.Sites, sel.Sites = nom, nom, len(sites), sites
	}
	afficherGroupe(w, r, d, v, sel, "", false, 0, "")
}

func creerGroupe(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	enregistrerGroupe(w, r, d, 0)
}

// enregistrerGroupe sert POST /sites/groups (gid 0 : création) et
// POST /sites/groups/{gid}.
func enregistrerGroupe(w http.ResponseWriter, r *http.Request, d *app.Deps, gid int64) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v := vueGroupe{ID: gid, Nom: r.PostFormValue("nom")}
	var actuels []int64
	if gid != 0 {
		nom, sites, err := lireGroupe(r, d, gid)
		if errors.Is(err, groupes.ErrIntrouvable) {
			groupeIntrouvable(w, r)
			return
		}
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.Ancien, v.Sites, actuels = nom, len(sites), sites
	}
	sel, action, q := selecteur.Lire(r, champSites)
	if action != "" {
		sel, err := selecteur.Appliquer(ctx, d, sel, action)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		afficherGroupe(w, r, d, v, sel, q, action == "?", 0, "")
		return
	}
	var err error
	if gid == 0 {
		gid, err = groupes.Creer(ctx, d, u, v.Nom)
	} else if strings.TrimSpace(v.Nom) != v.Ancien {
		err = groupes.Renommer(ctx, d, u, gid, v.Nom)
	}
	if errors.Is(err, groupes.ErrNom) {
		afficherGroupe(w, r, d, v, sel, "", false, http.StatusBadRequest, i18n.TC(ctx, "sites.groups.error.name"))
		return
	}
	if err == nil {
		var ajout []int64
		for _, s := range sel.Sites {
			if !slices.Contains(actuels, s) {
				ajout = append(ajout, s)
			}
		}
		if len(ajout) > 0 {
			err = groupes.AjouterSites(ctx, d, u, gid, ajout)
		}
	}
	for _, s := range actuels {
		if err == nil && !slices.Contains(sel.Sites, s) {
			err = groupes.RetirerSite(ctx, d, u, gid, s)
		}
	}
	if errors.Is(err, groupes.ErrSite) {
		afficherGroupe(w, r, d, v, sel, "", false, http.StatusBadRequest, i18n.TC(ctx, "sites.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/sites/groups/"+strconv.FormatInt(gid, 10), http.StatusSeeOther)
}

// archiverGroupe sert POST /sites/groups/{gid}/retire (« Supprimer le
// groupe ») : le groupe est archivé, ses sites restent.
func archiverGroupe(w http.ResponseWriter, r *http.Request, d *app.Deps, gid int64) {
	err := groupes.Archiver(r.Context(), d, app.UtilisateurDe(r.Context()), gid)
	switch {
	case errors.Is(err, groupes.ErrIntrouvable):
		groupeIntrouvable(w, r)
	case err != nil:
		erreurInterne(w, r, err)
	default:
		http.Redirect(w, r, "/sites/groups", http.StatusSeeOther)
	}
}
