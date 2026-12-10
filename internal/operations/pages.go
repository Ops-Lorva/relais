package operations

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// vueListe is the data of /operations.
type vueListe struct {
	Onglets      []ui.Onglet
	Puces        []ui.Puce
	Lignes       []ligneListe
	Boitiers     []option // ?device= filter
	BoitierID    int64
	Etat         string // ?state= filter
	Maintenant   int64
	PeutPreparer bool
}

// ligneListe is an operation of the list, with the displayed name of its
// connection.
type ligneListe struct {
	operation
	NomConnexion string
}

// option is a choice of a form list.
type option struct {
	ID      int64
	Libelle string
}

// vuePreparer is the data of the preparation form: without a box, the
// list of boxes; then its connections (connexions.Liste); the chosen
// connection and the rest of the form.
type vuePreparer struct {
	Boitiers     []option
	Boitier      *boitier
	Connexions   []connexions.Connexion
	Connexion    string
	Scripts      []option
	Fichiers     []option
	Identifiants []formulaire.Option
	Durees       []int
	Demande      Demande
}

// vueFiche is the data of /operations/{id}. NomConnexion: displayed name
// of the connection, "" if it no longer belongs to the box.
type vueFiche struct {
	Op           operation
	NomConnexion string
	Maintenant   int64
	PeutAnnuler  bool
}

func pageListe(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	q := r.URL.Query()
	v := vueListe{Maintenant: time.Now().Unix(), PeutPreparer: u.Peut(droits.ScriptsLancer), Etat: q.Get("state")}
	v.BoitierID, _ = strconv.ParseInt(q.Get("device"), 10, 64)
	tous, err := listerOperations(ctx, d, u, 0)
	if err != nil {
		erreur(w, r, err)
		return
	}
	// Filter by box: the boxes of the visible operations.
	vus := map[int64]bool{}
	var duBoitier []operation
	for _, o := range tous {
		if !vus[o.BoitierID] {
			vus[o.BoitierID] = true
			v.Boitiers = append(v.Boitiers, option{o.BoitierID, o.Boitier})
		}
		if v.BoitierID <= 0 || o.BoitierID == v.BoitierID {
			duBoitier = append(duBoitier, o)
		}
	}
	slices.SortFunc(v.Boitiers, func(a, b option) int { return strings.Compare(strings.ToLower(a.Libelle), strings.ToLower(b.Libelle)) })
	// Chips: all, then each present state, counted for the box.
	comptes := map[string]int{}
	for _, o := range duBoitier {
		comptes[o.Etat(v.Maintenant)]++
	}
	if _, ok := comptes[v.Etat]; !ok {
		v.Etat = ""
	}
	tout, _ := ui.Avec(r.URL, "state", "")
	v.Puces = []ui.Puce{{Libelle: i18n.TC(ctx, "operations.filter.all"), URL: tout, Compte: len(duBoitier), On: v.Etat == ""}}
	for _, e := range etatsOperation {
		if comptes[e] > 0 {
			lien, _ := ui.Avec(r.URL, "state", e)
			v.Puces = append(v.Puces, ui.Puce{Libelle: i18n.TC(ctx, "operations.state."+e), URL: lien, Compte: comptes[e], On: v.Etat == e})
		}
	}
	noms := map[int64]map[string]string{}
	for _, o := range duBoitier {
		if v.Etat != "" && o.Etat(v.Maintenant) != v.Etat {
			continue
		}
		if noms[o.BoitierID] == nil {
			noms[o.BoitierID] = map[string]string{}
			if cs, err := connexions.Liste(ctx, d, o.BoitierID); err == nil {
				for _, c := range cs {
					noms[o.BoitierID][c.Valeur] = c.Nom
				}
			}
		}
		l := ligneListe{operation: o, NomConnexion: noms[o.BoitierID][o.Connexion]}
		if l.NomConnexion == "" {
			l.NomConnexion = o.Connexion
		}
		v.Lignes = append(v.Lignes, l)
	}
	if v.Onglets, err = fiche.OngletsScripts(ctx, d, u, fiche.OngletOperations); err != nil {
		erreur(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "operations.title"), Nav: "operations", Donnees: v})
}

// etatsOperation is the order of the state chips.
var etatsOperation = []string{"prepared", "sent", "running", "done", "failed", "review", "expired", "cancelled"}

// pagePreparer renders the form, prefilled by ?boitier=&connexion=
// &script= (link of the Terminal tab) or by the old ?device=
// &connection=.
func pagePreparer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	q := r.URL.Query()
	premier := func(cles ...string) string {
		for _, c := range cles {
			if v := q.Get(c); v != "" {
				return v
			}
		}
		return ""
	}
	dem := Demande{Connexion: premier("connexion", "connection"), Jours: Durees[len(Durees)-1]}
	dem.BoitierID, _ = strconv.ParseInt(premier("boitier", "device"), 10, 64)
	dem.ScriptID, _ = strconv.ParseInt(q.Get("script"), 10, 64)
	afficherPreparer(w, r, d, dem, http.StatusOK, "")
}

// afficherPreparer renders the form for dem, with a refusal message.
func afficherPreparer(w http.ResponseWriter, r *http.Request, d *app.Deps, dem Demande, code int, message string) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v := vuePreparer{Durees: Durees, Demande: dem}
	titre := i18n.TC(ctx, "operations.prepare.title")
	var err error
	if v.Boitiers, err = boitiersPreparables(ctx, d, u); err != nil {
		erreur(w, r, err)
		return
	}
	if dem.BoitierID <= 0 {
		ui.Afficher(w, r, gabarits, "preparer", ui.Page{Code: code, Titre: titre, Nav: "operations", Donnees: v, Message: message})
		return
	}
	b, err := lireBoitier(ctx, d, u, dem.BoitierID)
	if err != nil {
		erreur(w, r, err)
		return
	}
	if !peutPreparer(u, b.siteID) {
		erreur(w, r, ErrInterdit)
		return
	}
	v.Boitier = &b
	if v.Connexions, err = connexions.Liste(ctx, d, b.ID); err != nil {
		erreur(w, r, err)
		return
	}
	for _, c := range v.Connexions {
		if c.Valeur == dem.Connexion {
			v.Connexion = c.Valeur
		}
	}
	if v.Connexion == "" {
		ui.Afficher(w, r, gabarits, "preparer", ui.Page{Code: code, Titre: titre, Nav: "operations", Donnees: v, Message: message})
		return
	}
	scripts, err := scriptsClient(ctx, d, b.ID)
	if err != nil {
		erreur(w, r, err)
		return
	}
	for _, s := range scripts {
		v.Scripts = append(v.Scripts, option{s.ID, s.Nom + " " + s.sp.Version})
	}
	if v.Fichiers, err = fichiersProposes(ctx, d, u, b); err != nil {
		erreur(w, r, err)
		return
	}
	v.Identifiants, _ = identifiants.Choisir(ctx, d, u, b.ID, portDe(v.Connexion))
	ui.Afficher(w, r, gabarits, "preparer", ui.Page{Code: code, Titre: titre, Nav: "operations", Donnees: v, Message: message})
}

// boitiersPreparables returns the boxes where u can prepare, by name; not
// the lite boxes, which run no operation.
func boitiersPreparables(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]option, error) {
	filtre, args := auth.FiltreBoitiers(u, "")
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, site_id FROM boitiers WHERE revoque_le IS NULL AND mode != ? AND `+filtre+` ORDER BY nom COLLATE NOCASE`,
		append([]any{agentproto.ModeLite}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []option
	for rows.Next() {
		var o option
		var site *int64
		if err := rows.Scan(&o.ID, &o.Libelle, &site); err != nil {
			return nil, err
		}
		if peutPreparer(u, site) {
			l = append(l, o)
		}
	}
	return l, rows.Err()
}

// fichiersProposes returns the files visible to u, from the library or
// the box's site (an image's compatibility is checked by the script at
// launch).
func fichiersProposes(ctx context.Context, d *app.Deps, u *app.Utilisateur, b boitier) ([]option, error) {
	filtre, args := bibliotheque.FiltreDossiers(u, "d")
	rows, err := d.DB.QueryContext(ctx, `SELECT f.id FROM fichiers f JOIN dossiers d ON d.id = f.dossier_id
		WHERE (d.site_id IS NULL OR d.site_id = ?) AND `+filtre+` ORDER BY f.nom COLLATE NOCASE LIMIT 500`, append([]any{b.siteID}, args...)...)
	if err != nil {
		return nil, err
	}
	var l []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		l = append(l, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var opts []option
	for _, id := range l {
		f, err := lireFichier(ctx, d, u, b, id, "")
		if errors.Is(err, ErrFichier) {
			continue
		}
		if err != nil {
			return nil, err
		}
		opts = append(opts, option{f.ID, f.Nom})
	}
	return opts, nil
}

func formInt(r *http.Request, cle string) int64 {
	n, _ := strconv.ParseInt(r.PostFormValue(cle), 10, 64)
	return n
}

func preparer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if err := r.ParseForm(); err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(r.Context(), "operations.error.form"))
		return
	}
	dem := Demande{BoitierID: formInt(r, "device"), Connexion: r.PostFormValue("connection"), ScriptID: formInt(r, "script"),
		FichierID: formInt(r, "file"), IdentifiantID: formInt(r, "credential"), LibererFlash: r.PostFormValue("free") == "1",
		Jours: int(formInt(r, "days")), Titre: r.PostFormValue("title"), Modeles: r.PostFormValue("models")}
	ctx := r.Context()
	id, err := Preparer(ctx, d, app.UtilisateurDe(ctx), dem)
	if err != nil {
		if cle := cleRefus(err); cle != "" {
			afficherPreparer(w, r, d, dem, http.StatusConflict, i18n.TC(ctx, cle))
			return
		}
		erreur(w, r, err)
		return
	}
	http.Redirect(w, r, "/operations/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// cleRefus returns the message of a preparation or cancellation refusal,
// "" for another error.
func cleRefus(err error) string {
	for _, c := range []struct {
		err error
		cle string
	}{
		{ErrDemande, "operations.error.form"},
		{ErrPublic, "operations.error.script"},
		{ErrConnexion, "operations.error.connection"},
		{ErrFichier, "operations.error.file"},
		{ErrIdentifiant, "operations.error.credential"},
		{ErrIdentifiantArchive, "operations.error.credential_archived"},
		{ErrAnnulee, "operations.error.cancelled"},
		{ErrDejaLancee, "operations.error.started"},
		{ErrExpiree, "operations.error.expired"},
		{ErrAgentAncien, "operations.error.agent"},
		{ErrLite, "operations.error.lite"},
	} {
		if errors.Is(err, c.err) {
			return c.cle
		}
	}
	return ""
}

func idChemin(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "operations.error.not_found"))
		return 0, false
	}
	return id, true
}

func pageFiche(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	afficherFiche(w, r, d, id, http.StatusOK, "")
}

func afficherFiche(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, code int, message string) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	o, err := lireOperation(ctx, d, u, id)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueFiche{Op: o, Maintenant: time.Now().Unix()}
	if c, err := connexionDe(ctx, d, o.BoitierID, o.Connexion); err == nil {
		v.NomConnexion = c.Nom
	}
	v.PeutAnnuler = peutPreparer(u, o.siteID) && o.AnnuleeLe == 0 && o.LanceeLe == 0 && o.TermineeLe == 0
	ui.Afficher(w, r, gabarits, "fiche", ui.Page{Code: code, Titre: o.Titre, Nav: "operations", Donnees: v, Message: message})
}

func annuler(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := Annuler(ctx, d, app.UtilisateurDe(ctx), id); err != nil {
		if cle := cleRefus(err); cle != "" {
			afficherFiche(w, r, d, id, http.StatusConflict, i18n.TC(ctx, cle))
			return
		}
		erreur(w, r, err)
		return
	}
	http.Redirect(w, r, "/operations/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func erreur(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrIntrouvable):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "operations.error.not_found"))
	case errors.Is(err, ErrInterdit):
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
	default:
		log.Printf("operations: %s : %v", r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
	}
}
