package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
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

// Rights groups (migration 850, internal/droits): Réglages ›
// Utilisateurs › Groupes de droits. An account has one group; the
// Administrateur group has all the rights and cannot be modified; the
// Technicien group can be modified but not archived (default group).
// Nothing is deleted: an archived group, a removed right carry retire_le.
// A group can only be archived without accounts. Writes under elevation,
// logged. An account's rights are reread at each request.

var (
	errGroupeNom     = errors.New("groupe de droits : nom requis")
	errGroupeNomPris = errors.New("groupe de droits : nom déjà pris")
	errGroupeSysteme = errors.New("groupe de droits : non modifiable")
	errGroupeOccupe  = errors.New("groupe de droits : des comptes l'ont")
	// errGroupeAuDela: a non-admin gives a group, or an account through
	// its group, a right they do not hold themselves.
	errGroupeAuDela = errors.New("rights group: a right its author does not hold")
)

// auDela says whether g holds a right that u, not admin, does not have.
func auDela(u *app.Utilisateur, g app.Droits) bool {
	if u.EstAdmin() {
		return false
	}
	for c := range g {
		if droits.Connu(c) && !u.Peut(c) {
			return true
		}
	}
	return false
}

// groupeAuDela says whether rights group id holds a right that u, not
// admin, does not have; an unknown group is left to groupePermis.
func groupeAuDela(ctx context.Context, q lecteur, u *app.Utilisateur, id int64) (bool, error) {
	if id == 0 || u.EstAdmin() {
		return false, nil
	}
	g, ok, err := lireGroupe(ctx, q, id)
	if err != nil || !ok {
		return false, err
	}
	return g.Systeme || auDela(u, g.Droits), nil
}

// groupeDroits is a current group.
type groupeDroits struct {
	ID      int64
	Nom     string
	Systeme bool // Administrateur: all the rights, not modifiable
	Comptes int
	Droits  app.Droits
}

// NbDroits counts the granted rights that are still in the catalog.
func (g groupeDroits) NbDroits() int {
	n := 0
	for c := range g.Droits {
		if droits.Connu(c) {
			n++
		}
	}
	return n
}

// Archivable says whether the group can be archived.
func (g groupeDroits) Archivable() bool {
	return !g.Systeme && g.ID != droits.GroupeTechnicien && g.Comptes == 0
}

type lecteur interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// shippedGroups are the names migration 850 gave groups 1 and 2, in the
// language of the hub's first admin, and the key of their display name.
// A shipped group still carrying one of these names was never renamed: it
// reads in the interface's language (a hub installed in French shows
// "Administrator" in English). A renamed group keeps its name.
var shippedGroups = map[int64]struct {
	cle  string
	noms []string
}{
	droits.GroupeAdministrateur: {"rights.shipped.admin", []string{"Administrateur", "Administrator", "Administrador"}},
	droits.GroupeTechnicien:     {"rights.shipped.technician", []string{"Technicien", "Technician", "Técnico"}},
}

// nomAffiche returns the display name of rights group id in the language.
func nomAffiche(langue string, id int64, nom string) string {
	if s, ok := shippedGroups[id]; ok && slices.Contains(s.noms, nom) {
		return i18n.T(langue, s.cle)
	}
	return nom
}

// nomOrigineTenu says whether nom is one of the shipped names of a
// shipped group other than id that still carries one: displayed in the
// interface's language, the two groups would read the same.
func nomOrigineTenu(ctx context.Context, q lecteur, id int64, nom string) (bool, error) {
	for sid, s := range shippedGroups {
		if sid == id || !slices.ContainsFunc(s.noms, func(n string) bool { return strings.EqualFold(n, nom) }) {
			continue
		}
		var actuel string
		err := q.QueryRowContext(ctx, `SELECT nom FROM groupes_droits WHERE id = ? AND retire_le IS NULL`, sid).Scan(&actuel)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if slices.Contains(s.noms, actuel) {
			return true, nil
		}
	}
	return false, nil
}

// listerGroupes returns the current groups, Administrateur first, under
// their display name in the context's language (nomAffiche).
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
		g.Nom = nomAffiche(i18n.LangueDe(ctx), g.ID, g.Nom)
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

// groupePermis checks the group chosen for an account: current
// (errGroupe), and without a management right for an account limited to
// certain sites (errGroupeSites: these rights cover the whole hub). 0: no
// group chosen, nothing to check.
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
	Groupe   *groupeDroits // nil: creation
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
		return gerer(auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }))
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

// EcrireGroupeDroits creates (id 0) or modifies a rights group: its name
// and its rights, which become the only ones granted. Returns its id.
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
	if !pris {
		pris, err = nomOrigineTenu(ctx, tx, id, nom)
		if err != nil {
			return 0, err
		}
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
	ajoutes := app.Droits{}
	for _, c := range voulus {
		if droits.Connu(c) {
			apres[c] = true
			if !avant[c] {
				ajoutes[c] = true
			}
		}
	}
	if auDela(u, ajoutes) {
		return 0, errGroupeAuDela
	}
	for c := range avant {
		// A retired code (droits.Connu) is left as it is.
		if droits.Connu(c) && !apres[c] {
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
	// Log detail: name, then the rights in the catalog's order.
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
	if errors.Is(err, errGroupeAuDela) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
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
		// Without accounts only, checked in the same write.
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
