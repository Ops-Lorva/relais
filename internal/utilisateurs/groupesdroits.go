package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Groupes de droits (migration 850, internal/droits) : Réglages ›
// Utilisateurs › Groupes de droits. Un compte a un groupe ; le groupe
// Administrateur a tous les droits et ne se modifie pas ; le groupe
// Technicien se modifie mais ne s'archive pas (groupe par défaut). Rien
// ne se supprime : un groupe archivé, un droit retiré portent retire_le.
// Un groupe ne s'archive que sans compte. Écritures sous élévation,
// journalisées. Les droits d'un compte sont relus à chaque requête.

var (
	errGroupeNom     = errors.New("groupe de droits : nom requis")
	errGroupeNomPris = errors.New("groupe de droits : nom déjà pris")
	errGroupeSysteme = errors.New("groupe de droits : non modifiable")
	errGroupeOccupe  = errors.New("groupe de droits : des comptes l'ont")
)

// groupeDroits est un groupe en cours.
type groupeDroits struct {
	ID      int64
	Nom     string
	Systeme bool // Administrateur : tous les droits, non modifiable
	Comptes int
	Droits  app.Droits
}

// NbDroits compte les droits accordés qui sont encore au catalogue.
func (g groupeDroits) NbDroits() int {
	n := 0
	for c := range g.Droits {
		if droits.Connu(c) {
			n++
		}
	}
	return n
}

// Archivable dit si le groupe peut être archivé.
func (g groupeDroits) Archivable() bool {
	return !g.Systeme && g.ID != droits.GroupeTechnicien && g.Comptes == 0
}

type lecteur interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// listerGroupes rend les groupes en cours, Administrateur d'abord.
func listerGroupes(ctx context.Context, q lecteur) ([]groupeDroits, error) {
	rows, err := q.QueryContext(ctx, `SELECT g.id, g.nom, g.systeme,
			(SELECT COUNT(*) FROM utilisateurs u WHERE u.groupe_droits_id = g.id),
			IFNULL((SELECT group_concat(d.droit, ',') FROM groupe_droits_en_cours d WHERE d.groupe_id = g.id), '')
		FROM groupes_droits g WHERE g.retire_le IS NULL ORDER BY g.systeme DESC, g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []groupeDroits
	for rows.Next() {
		var g groupeDroits
		if err := rows.Scan(&g.ID, &g.Nom, &g.Systeme, &g.Comptes, &g.Droits); err != nil {
			return nil, err
		}
		l = append(l, g)
	}
	return l, rows.Err()
}

func lireGroupe(ctx context.Context, q lecteur, id int64) (groupeDroits, bool, error) {
	l, err := listerGroupes(ctx, q)
	for _, g := range l {
		if g.ID == id {
			return g, true, err
		}
	}
	return groupeDroits{}, false, err
}

// groupePermis contrôle le groupe choisi pour un compte : en cours
// (errGroupe), et sans droit de gestion pour un compte limité à certains
// sites (errGroupeSites : ces droits portent sur tout le hub). 0 : pas de
// groupe choisi, rien à contrôler.
func groupePermis(ctx context.Context, q lecteur, id int64, tousSites bool) error {
	if id == 0 {
		return nil
	}
	g, ok, err := lireGroupe(ctx, q, id)
	switch {
	case err != nil:
		return err
	case !ok:
		return errGroupe
	case tousSites || g.Systeme:
		return nil
	}
	for c := range g.Droits {
		if droits.Connu(c) && !droits.Terrain(c) {
			return errGroupeSites
		}
	}
	return nil
}

type caseDroit struct {
	Code, Libelle string
	Coche         bool
}

type sectionDroits struct {
	Titre  string
	Droits []caseDroit
}

type vueGroupes struct{ Groupes []groupeDroits }

type vueGroupe struct {
	Groupe   *groupeDroits // nil : création
	Nom      string
	Sections []sectionDroits
	Ko       bool
}

func sectionsDe(ctx context.Context, coches app.Droits, tous bool) []sectionDroits {
	var l []sectionDroits
	for _, s := range droits.Sections {
		x := sectionDroits{Titre: i18n.TC(ctx, s.Cle)}
		for _, c := range s.Droits {
			x.Droits = append(x.Droits, caseDroit{Code: c, Libelle: i18n.TC(ctx, droits.Cle(c)), Coche: tous || coches[c]})
		}
		l = append(l, x)
	}
	return l
}

func monterGroupesDroits(mux *http.ServeMux, d *app.Deps) {
	eleve := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }))
	}
	mux.HandleFunc("GET /settings/rights", gerer(func(w http.ResponseWriter, r *http.Request) { pageGroupesDroits(w, r, d) }))
	mux.HandleFunc("GET /settings/rights/new", gerer(func(w http.ResponseWriter, r *http.Request) {
		afficherGroupe(w, r, http.StatusOK, "", vueGroupe{Sections: sectionsDe(r.Context(), nil, false)})
	}))
	mux.HandleFunc("GET /settings/rights/{id}", gerer(func(w http.ResponseWriter, r *http.Request) { pageGroupeDroits(w, r, d) }))
	mux.HandleFunc("POST /settings/rights", eleve(enregistrerGroupeDroits))
	mux.HandleFunc("POST /settings/rights/{id}", eleve(enregistrerGroupeDroits))
	mux.HandleFunc("POST /settings/rights/{id}/archive", eleve(archiverGroupeDroits))
}

func pageGroupesDroits(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	l, err := listerGroupes(r.Context(), d.DB)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "droits", ui.Page{Titre: i18n.TC(r.Context(), "rights.title"), Nav: "utilisateurs", Donnees: vueGroupes{Groupes: l}})
}

func afficherGroupe(w http.ResponseWriter, r *http.Request, code int, message string, v vueGroupe) {
	titre := i18n.TC(r.Context(), "rights.new")
	if v.Groupe != nil {
		titre = v.Groupe.Nom
	}
	ui.Afficher(w, r, gabarits, "droit", ui.Page{Titre: titre, Nav: "utilisateurs", Donnees: v, Code: code, Message: message})
}

func groupeDeLaRoute(w http.ResponseWriter, r *http.Request, d *app.Deps) (groupeDroits, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	g, ok := groupeDroits{}, false
	if err == nil {
		g, ok, err = lireGroupe(r.Context(), d.DB, id)
	} else {
		err = nil
	}
	if err != nil {
		erreurInterne(w, r, err)
		return g, false
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "rights.error.not_found"))
	}
	return g, ok
}

func pageGroupeDroits(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	g, ok := groupeDeLaRoute(w, r, d)
	if !ok {
		return
	}
	afficherGroupe(w, r, http.StatusOK, "", vueGroupe{Groupe: &g, Nom: g.Nom, Sections: sectionsDe(r.Context(), g.Droits, g.Systeme)})
}

func messageGroupe(ctx context.Context, err error) (string, bool) {
	switch {
	case errors.Is(err, errGroupeNom):
		return i18n.TC(ctx, "rights.error.name"), true
	case errors.Is(err, errGroupeNomPris):
		return i18n.TC(ctx, "rights.error.name_taken"), true
	case errors.Is(err, errGroupeSysteme):
		return i18n.TC(ctx, "rights.error.system"), true
	case errors.Is(err, errGroupeOccupe):
		return i18n.TC(ctx, "rights.error.in_use"), true
	}
	return "", false
}

// EcrireGroupeDroits crée (id 0) ou modifie un groupe de droits : son nom
// et ses droits, qui deviennent les seuls accordés. Rend son id.
func EcrireGroupeDroits(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, nom string, voulus []string) (int64, error) {
	nom = strings.TrimSpace(nom)
	if nom == "" || utf8.RuneCountInString(nom) > 60 {
		return 0, errGroupeNom
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	var pris bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM groupes_droits WHERE retire_le IS NULL AND id <> ? AND nom = ? COLLATE NOCASE)`, id, nom).Scan(&pris); err != nil {
		return 0, err
	}
	if pris {
		return 0, errGroupeNomPris
	}
	action, avant := "journal.rights_group_created", app.Droits{}
	if id == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO groupes_droits (nom, systeme, cree_le) VALUES (?, 0, ?)`, nom, maintenant)
		if err != nil {
			return 0, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	} else {
		g, ok, err := lireGroupe(ctx, tx, id)
		switch {
		case err != nil:
			return 0, err
		case !ok:
			return 0, errGroupe
		case g.Systeme:
			return 0, errGroupeSysteme
		}
		action, avant = "journal.rights_group_changed", g.Droits
		if _, err := tx.ExecContext(ctx, `UPDATE groupes_droits SET nom = ? WHERE id = ?`, nom, id); err != nil {
			return 0, err
		}
	}
	apres := app.Droits{}
	for _, c := range voulus {
		if droits.Connu(c) {
			apres[c] = true
		}
	}
	for c := range avant {
		if !apres[c] {
			if _, err := tx.ExecContext(ctx, `UPDATE groupe_droits SET retire_le = ? WHERE groupe_id = ? AND droit = ? AND retire_le IS NULL`, maintenant, id, c); err != nil {
				return 0, err
			}
		}
	}
	for c := range apres {
		if !avant[c] {
			if _, err := tx.ExecContext(ctx, `INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (?, ?, ?)`, id, c, maintenant); err != nil {
				return 0, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	// Détail du journal : nom, puis les droits dans l'ordre du catalogue.
	var codes []string
	for _, s := range droits.Sections {
		for _, c := range s.Droits {
			if apres[c] {
				codes = append(codes, c)
			}
		}
	}
	return id, journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, nom+" · "+strings.Join(codes, ", "))
}

func enregistrerGroupeDroits(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	var g *groupeDroits
	var id int64
	if r.PathValue("id") != "" {
		x, ok := groupeDeLaRoute(w, r, d)
		if !ok {
			return
		}
		g, id = &x, x.ID
	}
	if err := r.ParseForm(); err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "rights.error.name"))
		return
	}
	nom, voulus := r.PostForm.Get("nom"), r.PostForm["droits"]
	id, err := EcrireGroupeDroits(ctx, d, app.UtilisateurDe(ctx), id, nom, voulus)
	if message, ok := messageGroupe(ctx, err); ok {
		coches := app.Droits{}
		for _, c := range voulus {
			coches[c] = true
		}
		afficherGroupe(w, r, http.StatusUnprocessableEntity, message, vueGroupe{Groupe: g, Nom: nom, Sections: sectionsDe(ctx, coches, false), Ko: true})
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/rights", http.StatusSeeOther)
}

func archiverGroupeDroits(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	g, ok := groupeDeLaRoute(w, r, d)
	if !ok {
		return
	}
	u := app.UtilisateurDe(ctx)
	var err error
	switch {
	case g.Systeme || g.ID == droits.GroupeTechnicien:
		err = errGroupeSysteme
	default:
		// Sans compte seulement, contrôlé dans la même écriture.
		var res sql.Result
		res, err = d.DB.ExecContext(ctx, `UPDATE groupes_droits SET retire_le = ? WHERE id = ? AND retire_le IS NULL
			AND NOT EXISTS (SELECT 1 FROM utilisateurs WHERE groupe_droits_id = ?)`, time.Now().Unix(), g.ID, g.ID)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				err = errGroupeOccupe
			}
		}
	}
	if message, ok := messageGroupe(ctx, err); ok {
		afficherGroupe(w, r, http.StatusConflict, message, vueGroupe{Groupe: &g, Nom: g.Nom, Sections: sectionsDe(ctx, g.Droits, false), Ko: true})
		return
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.rights_group_archived", g.Nom)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/rights", http.StatusSeeOther)
}
