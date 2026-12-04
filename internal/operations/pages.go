package operations

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// vueListe est la donnée de /operations.
type vueListe struct {
	Operations   []operation
	Maintenant   int64
	BoitierID    int64 // filtre ?device=
	PeutPreparer bool
}

// option est un choix d'une liste du formulaire.
type option struct {
	ID      int64
	Libelle string
}

// vuePreparer est la donnée du formulaire de préparation : sans boîtier,
// la liste des boîtiers ; puis ses connexions déclarées ; la connexion
// choisie, l'équipement lu dessus et le reste du formulaire.
type vuePreparer struct {
	Boitiers     []option
	Boitier      *boitier
	Connexions   []string
	Connexion    string
	Equipement   *equipement
	Scripts      []option
	Fichiers     []option
	Identifiants []formulaire.Option
	Durees       []int
	Demande      Demande
}

// vueFiche est la donnée de /operations/{id}.
type vueFiche struct {
	Op          operation
	Maintenant  int64
	PeutAnnuler bool
}

func pageListe(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v := vueListe{Maintenant: time.Now().Unix(), PeutPreparer: u.EstAdmin() || u.Role == "technicien"}
	v.BoitierID, _ = strconv.ParseInt(r.URL.Query().Get("device"), 10, 64)
	var err error
	if v.Operations, err = listerOperations(ctx, d, u, v.BoitierID); err != nil {
		erreur(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "operations.title"), Nav: "operations", Donnees: v})
}

func pagePreparer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	q := r.URL.Query()
	dem := Demande{Connexion: q.Get("connection"), Jours: Durees[len(Durees)-1]}
	dem.BoitierID, _ = strconv.ParseInt(q.Get("device"), 10, 64)
	afficherPreparer(w, r, d, dem, http.StatusOK, "")
}

// afficherPreparer rend le formulaire pour dem, avec un message de refus.
func afficherPreparer(w http.ResponseWriter, r *http.Request, d *app.Deps, dem Demande, code int, message string) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v := vuePreparer{Durees: Durees, Demande: dem}
	titre := i18n.TC(ctx, "operations.prepare.title")
	if dem.BoitierID <= 0 {
		var err error
		if v.Boitiers, err = boitiersPreparables(ctx, d, u); err != nil {
			erreur(w, r, err)
			return
		}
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
	if v.Connexions, err = connexionsDeclarees(ctx, d, b); err != nil {
		erreur(w, r, err)
		return
	}
	if slices.Contains(v.Connexions, dem.Connexion) {
		v.Connexion = dem.Connexion
	}
	if v.Connexion == "" {
		ui.Afficher(w, r, gabarits, "preparer", ui.Page{Code: code, Titre: titre, Nav: "operations", Donnees: v, Message: message})
		return
	}
	e, connu, err := equipementSur(ctx, d, b, v.Connexion)
	if err != nil {
		erreur(w, r, err)
		return
	}
	if connu {
		v.Equipement = &e
	}
	scripts, err := scriptsClient(ctx, d, b.ID)
	if err != nil {
		erreur(w, r, err)
		return
	}
	for _, s := range scripts {
		v.Scripts = append(v.Scripts, option{s.ID, s.Nom + " " + s.sp.Version})
	}
	if v.Fichiers, err = fichiersProposes(ctx, d, u, b, v.Equipement); err != nil {
		erreur(w, r, err)
		return
	}
	v.Identifiants, _ = identifiants.Choisir(ctx, d, u, b.ID, portDe(v.Connexion))
	ui.Afficher(w, r, gabarits, "preparer", ui.Page{Code: code, Titre: titre, Nav: "operations", Donnees: v, Message: message})
}

// boitiersPreparables rend les boîtiers où u peut préparer, par nom.
func boitiersPreparables(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]option, error) {
	filtre, args := auth.FiltreBoitiers(u, "")
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, site_id FROM boitiers WHERE revoque_le IS NULL AND `+filtre+` ORDER BY nom COLLATE NOCASE`, args...)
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

// connexionsDeclarees rend les connexions déclarées sur le boîtier : ses
// ports console, puis les adresses SSH et telnet que le coffre y accepte
// (executions.ConnexionDeclaree).
func connexionsDeclarees(ctx context.Context, d *app.Deps, b boitier) ([]string, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT 'console:' || port_id FROM ports_console WHERE boitier_id = ?
		UNION ALL SELECT * FROM (SELECT DISTINCT c.type || ':' || c.adresse FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
			WHERE c.type IN ('ssh', 'telnet') AND c.adresse IS NOT NULL AND e.candidat = 0
			AND (c.boitier_id = ? OR e.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))
			UNION SELECT t.type || ':' || c.adresse FROM candidats c, (SELECT 'ssh' AS type UNION ALL SELECT 'telnet') t
			WHERE c.source = 'manuel' AND c.retire_le IS NULL AND (c.boitier_id = ? OR (c.site_id IS NOT NULL AND c.site_id = ?)) ORDER BY 1)`,
		b.ID, b.ID, b.ID, b.siteID, b.ID, b.siteID)
	if err != nil {
		return nil, err
	}
	var brut []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return nil, err
		}
		brut = append(brut, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var l []string
	for _, c := range brut {
		if typ, adresse, _ := strings.Cut(c, ":"); typ != "console" {
			a, err := netip.ParseAddr(adresse)
			if err != nil {
				continue
			}
			c = typ + ":" + a.String()
		}
		if slices.Contains(l, c) {
			continue
		}
		if ok, err := executions.ConnexionDeclaree(ctx, d, b.ID, c); err != nil {
			return nil, err
		} else if ok {
			l = append(l, c)
		}
	}
	return l, nil
}

// fichiersProposes rend les fichiers visibles par u, de la bibliothèque ou
// du site du boîtier ; une image seulement si elle est compatible avec
// l'équipement lu (aucune sans équipement).
func fichiersProposes(ctx context.Context, d *app.Deps, u *app.Utilisateur, b boitier, e *equipement) ([]option, error) {
	filtre, args := auth.FiltreBoitiers(u, "d")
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
		if f.image() && (e == nil || !compatible(*e, f)) {
			continue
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
		Jours: int(formInt(r, "days")), Titre: r.PostFormValue("title")}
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

// cleRefus rend le message d'un refus de préparation ou d'annulation, ""
// pour une autre erreur.
func cleRefus(err error) string {
	for _, c := range []struct {
		err error
		cle string
	}{
		{ErrDemande, "operations.error.form"},
		{ErrPublic, "operations.error.script"},
		{ErrConnexion, "operations.error.connection"},
		{ErrEquipement, "operations.error.equipment"},
		{ErrFichier, "operations.error.file"},
		{ErrIncompatible, "operations.error.incompatible"},
		{ErrPlace, "operations.error.space"},
		{ErrSansAccord, "operations.error.consent"},
		{ErrIdentifiant, "operations.error.credential"},
		{ErrAnnulee, "operations.error.cancelled"},
		{ErrDejaLancee, "operations.error.started"},
		{ErrExpiree, "operations.error.expired"},
		{ErrAgentAncien, "operations.error.agent"},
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
