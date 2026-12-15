package sites

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/groupes"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/transferts"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// tete reads the header of site {id} for the given tab; false (404
// rendered) if the site is unknown or invisible.
func tete(w http.ResponseWriter, r *http.Request, d *app.Deps, onglet string) (fiche.TeteSite, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var t fiche.TeteSite
	if err == nil {
		t, err = fiche.Site(r.Context(), d, app.UtilisateurDe(r.Context()), id)
	}
	switch {
	case err == nil:
		t.Onglet = onglet
		return t, true
	case errors.Is(err, fiche.ErrIntrouvable) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, strconv.ErrRange):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sites.error.not_found"))
	default:
		erreurInterne(w, r, err)
	}
	return t, false
}

// ongletSite serves GET /sites/{id}/{x} other than groups: files, access.
func ongletSite(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	switch r.PathValue("x") {
	case "files":
		pageFichiers(w, r, d)
	case "access":
		pageAcces(w, r, d)
	default:
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sites.error.not_found"))
	}
}

// console is a console badge of a box in the Aperçu.
type console struct {
	C, Nom, Etat string
}

type boitierApercu struct {
	BoitierSite
	Consoles []console
}

// consolesDe returns the console badges of box b: off for an offline box
// whose console has an adapter.
func consolesDe(ctx context.Context, d *app.Deps, b BoitierSite) ([]console, error) {
	l, err := connexions.Liste(ctx, d, b.ID)
	var cs []console
	for _, c := range l {
		if c.Type == "console" {
			etat := c.Etat
			if !b.EnLigne && etat != "none" {
				etat = "off"
			}
			cs = append(cs, console{C: strings.TrimPrefix(c.Valeur, "console:"), Nom: c.Nom, Etat: etat})
		}
	}
	return cs, err
}

// apercu is the data of the fiche template (Aperçu tab).
type apercu struct {
	Tete fiche.TeteSite
	Site
	Boitiers   []boitierApercu
	Groupes    []lien
	Historique []passage
	Doc        docsite.Resume
}

func voir(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	t, ok := tete(w, r, d, "apercu")
	if !ok {
		return
	}
	ctx := r.Context()
	v := apercu{Tete: t}
	var err error
	if v.Site, err = LireSite(ctx, d, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Surveys are left out of the summary for a client (docsite.lireReleve).
	if v.Doc, err = docsite.Resumer(ctx, d, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if t.Client {
		// A client: the documentation summary and the location only; neither
		// boxes, groups, history nor the site's notes are loaded.
		v.Notes = ""
		ui.Afficher(w, r, gabarits, "fiche", ui.Page{Titre: t.Nom, Nav: "sites", Donnees: v})
		return
	}
	boitiers, err := BoitiersDuSite(ctx, d, t.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, b := range boitiers {
		v.Boitiers = append(v.Boitiers, boitierApercu{BoitierSite: b})
	}
	for i := range v.Boitiers {
		if v.Boitiers[i].Consoles, err = consolesDe(ctx, d, v.Boitiers[i].BoitierSite); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	gs, err := groupes.GroupesDeSite(ctx, d, t.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, g := range gs {
		v.Groupes = append(v.Groupes, lien{ID: g.ID, Nom: g.Nom})
	}
	if err := parcourir(ctx, d, `SELECT b.nom, h.du, h.au FROM boitier_sites h JOIN boitiers b ON b.id = h.boitier_id
		WHERE h.site_id = ? ORDER BY h.du DESC`, []any{t.ID}, func(rows *sql.Rows) error {
		var p passage
		if err := rows.Scan(&p.Nom, &p.Du, &p.Au); err != nil {
			return err
		}
		v.Historique = append(v.Historique, p)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "fiche", ui.Page{Titre: t.Nom, Nav: "sites", Donnees: v})
}

// The site's files.

// Folders offered to the filter and to uploads: configurations (the
// site's sensitive folder), plans (the site's Plans folder) and results
// (the rest).
const (
	dossierConfigs   = "configs"
	dossierPlans     = "plans"
	dossierResultats = "results"
)

// fichierSite is a row of the Fichiers tab.
type fichierSite struct {
	ID         int64
	Nom        string
	Dossier    string // folder name, "" for the site's root
	Sensible   bool
	Plan       bool // filed in the site's Plans folder
	Affichable bool // image or PDF, shown in the browser
	Taille, Le int64
	Par        string
	BoitierID  int64
	Boitier    string
	Execution  string
	EnEvidence bool
}

// Categorie returns configs, plans or results.
func (f fichierSite) Categorie() string {
	if f.Sensible {
		return dossierConfigs
	}
	if f.Plan {
		return dossierPlans
	}
	return dossierResultats
}

// envoi is the "Envoyer vers…" panel of a file.
type envoi struct {
	Fichier  fichierSite
	Boitiers []BoitierSite
	Durees   []int
}

// vueFichiers is the data of the fichiers template.
type vueFichiers struct {
	Tete             fiche.TeteSite
	D, Q             string
	Tout             int
	Configs, Results int
	Plans            int
	Lignes           []fichierSite
	PeutDeposer      bool
	// Depot: upload window returned open (?add=1, without a script).
	Depot      bool
	Precedente string
	Suivante   string
	Envoi      *envoi
}

// durees are the service windows offered for a send, in hours (those of
// the library).
var durees = []int{2, 8, 24}

// fichiersDuSite returns the files of the site's tree, from most recent
// to oldest, with their folder, their sensitivity and their original drop.
func fichiersDuSite(ctx context.Context, d *app.Deps, site int64) ([]fichierSite, error) {
	affiche, err := bibliotheque.NomsAffiches(ctx, d)
	if err != nil {
		return nil, err
	}
	var l []fichierSite
	err = parcourir(ctx, d, `WITH RECURSIVE arbre (id, racine, sensible) AS (
			SELECT id, 1, sensible FROM dossiers WHERE site_id = ? AND parent_id IS NULL
			UNION ALL
			SELECT x.id, 0, MAX(x.sensible, a.sensible) FROM dossiers x JOIN arbre a ON x.parent_id = a.id
		)
		SELECT f.id, f.nom, CASE WHEN a.racine THEN '' ELSE o.nom END, a.sensible, IFNULL(f.taille, 0), IFNULL(f.ajoute_le, 0),
			IFNULL(u.nom, ''), IFNULL(dp.boitier_id, 0), IFNULL(b.nom, ''), IFNULL(dp.execution_id, ''), o.id, o.sensible,
			IFNULL((SELECT p.parent_id IS NULL FROM dossiers p WHERE p.id = o.parent_id), 0)
		FROM fichiers f JOIN arbre a ON a.id = f.dossier_id JOIN dossiers o ON o.id = f.dossier_id
		LEFT JOIN utilisateurs u ON u.id = f.ajoute_par
		LEFT JOIN depots dp ON dp.id = (SELECT MIN(id) FROM depots WHERE fichier_id = f.id)
		LEFT JOIN boitiers b ON b.id = dp.boitier_id
		ORDER BY f.ajoute_le DESC, f.id DESC`, []any{site}, func(rows *sql.Rows) error {
		var f fichierSite
		var dossier int64
		var sensible, sousRacine bool
		if err := rows.Scan(&f.ID, &f.Nom, &f.Dossier, &f.Sensible, &f.Taille, &f.Le, &f.Par, &f.BoitierID, &f.Boitier, &f.Execution,
			&dossier, &sensible, &sousRacine); err != nil {
			return err
		}
		f.Plan = !f.Sensible && sousRacine && f.Dossier == bibliotheque.DossierPlans
		f.Affichable = !f.Sensible && bibliotheque.TypeAffichable(f.Nom) != ""
		f.Dossier = affiche(dossier, 0, f.Dossier, sensible, sousRacine)
		l = append(l, f)
		return nil
	})
	return l, err
}

// Fichier is a file of a site's tree, as the Fichiers tab lists it:
// Dossier, the displayed name of its folder ("" at the site's root); Le,
// its drop.
type Fichier struct {
	ID         int64
	Nom        string
	Dossier    string
	Taille, Le int64
}

// Fichiers returns the files of the site's tree, from most recent to
// oldest. The site must have been checked by the caller.
func Fichiers(ctx context.Context, d *app.Deps, siteID int64) ([]Fichier, error) {
	tous, err := fichiersDuSite(ctx, d, siteID)
	l := make([]Fichier, len(tous))
	for k, f := range tous {
		l[k] = Fichier{ID: f.ID, Nom: f.Nom, Dossier: f.Dossier, Taille: f.Taille, Le: f.Le}
	}
	return l, err
}

// idParam reads a positive identifier, false otherwise.
func idParam(v string) (int64, bool) {
	id, err := strconv.ParseInt(v, 10, 64)
	return id, err == nil && id > 0
}

func pageFichiers(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherFichiers(w, r, d, http.StatusOK, "")
}

func afficherFichiers(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	t, ok := tete(w, r, d, "files")
	if !ok {
		return
	}
	ctx := r.Context()
	if !t.VoitFichiers {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	p := r.URL.Query()
	v := vueFichiers{Tete: t, D: p.Get("d"), Q: strings.TrimSpace(p.Get("q"))}
	if v.D != dossierConfigs && v.D != dossierPlans && v.D != dossierResultats {
		v.D = ""
	}
	tous, err := fichiersDuSite(ctx, d, t.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	// ?f=: a file of this site only; it stays shown whatever the filter and
	// the search.
	var f int64
	if s := p.Get("f"); s != "" {
		var ok bool
		f, ok = idParam(s)
		if !ok || !slices.ContainsFunc(tous, func(x fichierSite) bool { return x.ID == f }) {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "sites.error.not_found"))
			return
		}
	}
	q := plier(v.Q)
	var lignes []fichierSite
	for _, x := range tous {
		v.Tout++
		switch x.Categorie() {
		case dossierConfigs:
			v.Configs++
		case dossierPlans:
			v.Plans++
		default:
			v.Results++
		}
		x.EnEvidence = x.ID == f
		if x.EnEvidence || ((v.D == "" || v.D == x.Categorie()) && strings.Contains(plier(x.Nom), q)) {
			lignes = append(lignes, x)
		}
	}
	page, _ := strconv.Atoi(p.Get("page"))
	if i := slices.IndexFunc(lignes, func(x fichierSite) bool { return x.EnEvidence }); i >= 0 {
		page = i/parPage + 1
	}
	page = max(1, min(page, (len(lignes)+parPage-1)/parPage))
	debut := (page - 1) * parPage
	v.Lignes = lignes[min(debut, len(lignes)):min(debut+parPage, len(lignes))]
	if page > 1 {
		v.Precedente = adresseFichiers(t.ID, v.D, v.Q, page-1)
	}
	if debut+parPage < len(lignes) {
		v.Suivante = adresseFichiers(t.ID, v.D, v.Q, page+1)
	}
	u := app.UtilisateurDe(ctx)
	v.PeutDeposer = CanUploadFiles(u, t.ID)
	v.Depot = v.PeutDeposer && p.Get("add") == "1"
	if p.Get("side") == "send" && f != 0 && v.PeutDeposer {
		e := &envoi{Durees: durees}
		e.Fichier = tous[slices.IndexFunc(tous, func(x fichierSite) bool { return x.ID == f })]
		if err := parcourir(ctx, d, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom`, []any{t.ID}, func(rows *sql.Rows) error {
			var b BoitierSite
			if err := rows.Scan(&b.ID, &b.Nom); err != nil {
				return err
			}
			// A lite box serves no file.
			if d.Agents.Lite(b.ID) {
				return nil
			}
			b.EnLigne = d.Agents.EnLigne(b.ID)
			e.Boitiers = append(e.Boitiers, b)
			return nil
		}); err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.Envoi = e
	}
	ui.Afficher(w, r, gabarits, "fichiers", ui.Page{Titre: t.Nom, Nav: "sites", Donnees: v, Message: message, Code: code})
}

// fichierDuSite returns file {fid} if it belongs to the tree of site {id}
// visible to the user; 404 rendered otherwise.
func fichierDuSite(w http.ResponseWriter, r *http.Request, d *app.Deps) (int64, fichierSite, bool) {
	id, ok1 := idParam(r.PathValue("id"))
	fid, ok2 := idParam(r.PathValue("fid"))
	ctx := r.Context()
	if ok1 && ok2 && auth.PeutVoirSite(app.UtilisateurDe(ctx), &id) {
		l, err := fichiersDuSite(ctx, d, id)
		if err != nil {
			erreurInterne(w, r, err)
			return 0, fichierSite{}, false
		}
		if i := slices.IndexFunc(l, func(x fichierSite) bool { return x.ID == fid }); i >= 0 {
			return id, l[i], true
		}
	}
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "sites.error.not_found"))
	return 0, fichierSite{}, false
}

// envoyerVers serves POST /sites/{id}/files/{fid}/send, for whoever has
// fichiers.site: the file is served to a box; sensitive file: elevation required, then the right to
// act, box of the same site and journal checked by transferts.Preparer.
func envoyerVers(d *app.Deps) http.HandlerFunc {
	envoyer := func(w http.ResponseWriter, r *http.Request) {
		id, f, ok := fichierDuSite(w, r, d)
		if !ok {
			return
		}
		ctx := r.Context()
		retour := "/sites/" + strconv.FormatInt(id, 10) + "/files?f=" + strconv.FormatInt(f.ID, 10)
		boitier, ok := idParam(r.PostFormValue("boitier"))
		heures, err := strconv.Atoi(r.PostFormValue("duree"))
		if !ok || err != nil || !slices.Contains(durees, heures) {
			ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sites.files.send.error"))
			return
		}
		_, err = transferts.Preparer(ctx, d, app.UtilisateurDe(ctx), boitier, f.ID, time.Duration(heures)*time.Hour)
		switch {
		case errors.Is(err, transferts.ErrIntrouvable):
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "sites.error.not_found"))
		case errors.Is(err, transferts.ErrElevation), errors.Is(err, transferts.ErrSensible):
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		case errors.Is(err, transferts.ErrHorsLigne):
			ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "sites.files.send.offline"))
		case errors.Is(err, transferts.ErrLite):
			ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "sites.files.send.lite"))
		case err != nil:
			erreurInterne(w, r, err)
		default:
			http.Redirect(w, r, retour, http.StatusSeeOther)
		}
	}
	eleve := auth.ExigerElevation(d, envoyer)
	return func(w http.ResponseWriter, r *http.Request) {
		_, f, ok := fichierDuSite(w, r, d)
		if !ok {
			return
		}
		if !app.UtilisateurDe(r.Context()).Peut(droits.FichiersSite) {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
			return
		}
		if f.Sensible {
			eleve(w, r)
			return
		}
		envoyer(w, r)
	}
}

// deposer serves POST /sites/{id}/files (multipart: dossier, fichier):
// configs files into the sensitive configurations folder, plans into the
// Plans folder, results at the site's root. Allowed to whoever can act
// on the site.
func deposer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id, ok := idParam(r.PathValue("id"))
	if !ok || !auth.PeutVoirSite(u, &id) || !siteExiste(ctx, d, id) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "sites.error.not_found"))
		return
	}
	if !CanUploadFiles(u, id) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, d.Cfg.TailleMaxEnvoi+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sites.files.error"))
		return
	}
	dossier := ""
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sites.files.error"))
			return
		}
		switch part.FormName() {
		case "elevation":
			// The form's elevation token, delivered before the file.
			b, _ := io.ReadAll(io.LimitReader(part, 256))
			if r, _, err = auth.ElevationDuChamp(r, d, strings.TrimSpace(string(b))); err != nil {
				ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "sites.files.error"))
				return
			}
			ctx = r.Context()
			continue
		case "dossier":
			b, _ := io.ReadAll(io.LimitReader(part, 32))
			dossier = strings.TrimSpace(string(b))
			continue
		case "fichier":
		default:
			continue
		}
		fid, err := AddFile(ctx, d, u, id, dossier, part.FileName(), part)
		switch {
		case errors.Is(err, ErrElevationRequired):
			// Sensitive folder: the token comes as a parameter or in a header.
			auth.RefuserSansElevation(w, r, d)
		case bibliotheque.EstDoublon(err):
			afficherFichiers(w, r, d, http.StatusConflict, i18n.TC(ctx, "sites.files.error.taken"))
		case err != nil:
			log.Printf("sites: dépôt dans le site %d : %v", id, err)
			ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sites.files.error"))
		default:
			http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10)+"/files?f="+strconv.FormatInt(fid, 10), http.StatusSeeOther)
		}
		return
	}
	ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sites.files.error"))
}

// CanUploadFiles says whether u can drop files into site id: whoever can
// act on the site, with the site files right.
func CanUploadFiles(u *app.Utilisateur, id int64) bool {
	return auth.PeutAgir(u, &id) && u.Peut(droits.FichiersSite)
}

// ErrElevationRequired: dropping into the sensitive configurations folder
// requires a request under elevation (auth.Eleve).
var ErrElevationRequired = errors.New("sites: elevation required")

// AddFile drops file name, read from src, into folder of site id
// (configs, plans; anything else: the site's root) on behalf of u, and
// journals it; returns its id. The caller checks that u sees the site and
// CanUploadFiles.
func AddFile(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, folder, name string, src io.Reader) (int64, error) {
	var folderID int64
	var err error
	switch folder {
	case dossierConfigs:
		if !auth.Eleve(ctx) {
			return 0, ErrElevationRequired
		}
		folderID, err = bibliotheque.DossierSensibleDuSite(ctx, d, id, bibliotheque.DossierConfigurations)
	case dossierPlans:
		folderID, err = bibliotheque.DossierDuSite(ctx, d, id, bibliotheque.DossierPlans)
	default:
		folderID, err = bibliotheque.RacineSite(ctx, d, id)
	}
	if err != nil {
		return 0, err
	}
	fid, err := bibliotheque.AjouterFichier(ctx, d, folderID, name, src, u.ID)
	if err != nil {
		return 0, err
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "sites.audit.file_added", name); err != nil {
		log.Printf("sites: journal : %v", err)
	}
	return fid, nil
}

// adresseFichiers returns the address of page n of the Fichiers tab.
func adresseFichiers(site int64, dossier, q string, n int) string {
	p := url.Values{"page": {strconv.Itoa(n)}}
	if dossier != "" {
		p.Set("d", dossier)
	}
	if q != "" {
		p.Set("q", q)
	}
	return "/sites/" + strconv.FormatInt(site, 10) + "/files?" + p.Encode()
}

func siteExiste(ctx context.Context, d *app.Deps, id int64) bool {
	var n int
	d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE id = ?`, id).Scan(&n)
	return n > 0
}
