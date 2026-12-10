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
	"github.com/Ops-Lorva/relais/internal/transferts"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// tete lit l'en-tête du site {id} pour l'onglet donné ; faux (404 rendu)
// si le site est inconnu ou invisible.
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

// ongletSite sert GET /sites/{id}/{x} hors groupes : files, access.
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

// console est une pastille de console d'un boîtier de l'Aperçu.
type console struct {
	C, Nom, Etat string
}

type boitierApercu struct {
	BoitierSite
	Consoles []console
}

// consolesDe rend les pastilles de console du boîtier b : off pour un
// boîtier hors ligne dont la console a un adaptateur.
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

// apercu est la donnée du gabarit fiche (onglet Aperçu).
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
	if v.Doc, err = docsite.Resumer(ctx, d, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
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

// Fichiers du site.

// Dossiers proposés au filtre et au dépôt : configurations (dossier
// sensible du site), plans (dossier Plans du site) et résultats (le
// reste).
const (
	dossierConfigs   = "configs"
	dossierPlans     = "plans"
	dossierResultats = "results"
)

// fichierSite est une ligne de l'onglet Fichiers.
type fichierSite struct {
	ID         int64
	Nom        string
	Dossier    string // nom du dossier, "" pour la racine du site
	Sensible   bool
	Plan       bool // rangé dans le dossier Plans du site
	Affichable bool // image ou PDF, montré dans le navigateur
	Taille, Le int64
	Par        string
	BoitierID  int64
	Boitier    string
	Execution  string
	EnEvidence bool
}

// Categorie rend configs, plans ou results.
func (f fichierSite) Categorie() string {
	if f.Sensible {
		return dossierConfigs
	}
	if f.Plan {
		return dossierPlans
	}
	return dossierResultats
}

// envoi est le panneau « Envoyer vers… » d'un fichier.
type envoi struct {
	Fichier  fichierSite
	Boitiers []BoitierSite
	Durees   []int
}

// vueFichiers est la donnée du gabarit fichiers.
type vueFichiers struct {
	Tete             fiche.TeteSite
	D, Q             string
	Tout             int
	Configs, Results int
	Plans            int
	Lignes           []fichierSite
	PeutDeposer      bool
	// Depot : fenêtre de dépôt rendue ouverte (?add=1, sans script).
	Depot      bool
	Precedente string
	Suivante   string
	Envoi      *envoi
}

// durees sont les fenêtres de service proposées pour un envoi, en heures
// (celles de la bibliothèque).
var durees = []int{2, 8, 24}

// fichiersDuSite rend les fichiers de l'arbre du site, du plus récent au
// plus ancien, avec leur dossier, leur sensibilité et leur dépôt d'origine.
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

// Fichier est un fichier de l'arbre d'un site, tel que le liste l'onglet
// Fichiers : Dossier, le nom affiché de son dossier ("" à la racine du
// site) ; Le, son dépôt.
type Fichier struct {
	ID         int64
	Nom        string
	Dossier    string
	Taille, Le int64
}

// Fichiers rend les fichiers de l'arbre du site, du plus récent au plus
// ancien. Le site doit avoir été contrôlé par l'appelant.
func Fichiers(ctx context.Context, d *app.Deps, siteID int64) ([]Fichier, error) {
	tous, err := fichiersDuSite(ctx, d, siteID)
	l := make([]Fichier, len(tous))
	for k, f := range tous {
		l[k] = Fichier{ID: f.ID, Nom: f.Nom, Dossier: f.Dossier, Taille: f.Taille, Le: f.Le}
	}
	return l, err
}

// idParam lit un identifiant positif, faux sinon.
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
	// ?f= : un fichier de ce site seulement ; il reste montré quels que
	// soient le filtre et la recherche.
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
	v.PeutDeposer = auth.PeutAgir(u, &t.ID) && u.Peut(droits.FichiersSite)
	v.Depot = v.PeutDeposer && p.Get("add") == "1"
	if p.Get("side") == "send" && f != 0 && v.PeutDeposer {
		e := &envoi{Durees: durees}
		e.Fichier = tous[slices.IndexFunc(tous, func(x fichierSite) bool { return x.ID == f })]
		if err := parcourir(ctx, d, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom`, []any{t.ID}, func(rows *sql.Rows) error {
			var b BoitierSite
			if err := rows.Scan(&b.ID, &b.Nom); err != nil {
				return err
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

// fichierDuSite rend le fichier {fid} s'il appartient à l'arbre du site
// {id} visible par l'utilisateur ; 404 rendu sinon.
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

// envoyerVers sert POST /sites/{id}/files/{fid}/send : le fichier est
// servi à un boîtier ; fichier sensible : élévation exigée, puis droit
// d'agir, boîtier du même site et journal contrôlés par
// transferts.Preparer.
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
		if f.Sensible {
			eleve(w, r)
			return
		}
		envoyer(w, r)
	}
}

// deposer sert POST /sites/{id}/files (multipart : dossier, fichier) :
// configs range dans le dossier sensible des configurations, plans dans le
// dossier Plans, results à
// la racine du site. Permis à qui peut agir sur le site.
func deposer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id, ok := idParam(r.PathValue("id"))
	if !ok || !auth.PeutVoirSite(u, &id) || !siteExiste(ctx, d, id) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "sites.error.not_found"))
		return
	}
	if !auth.PeutAgir(u, &id) || !u.Peut(droits.FichiersSite) {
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
			// Jeton d'élévation du formulaire, livré avant le fichier.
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
		var dossierID int64
		switch dossier {
		case dossierConfigs:
			if !auth.Eleve(ctx) {
				// Dossier sensible : le jeton vient en paramètre ou en en-tête.
				auth.RefuserSansElevation(w, r, d)
				return
			}
			dossierID, err = bibliotheque.DossierSensibleDuSite(ctx, d, id, bibliotheque.DossierConfigurations)
		case dossierPlans:
			dossierID, err = bibliotheque.DossierDuSite(ctx, d, id, bibliotheque.DossierPlans)
		default:
			dossierID, err = bibliotheque.RacineSite(ctx, d, id)
		}
		var fid int64
		if err == nil {
			fid, err = bibliotheque.AjouterFichier(ctx, d, dossierID, part.FileName(), part, u.ID)
		}
		switch {
		case bibliotheque.EstDoublon(err):
			afficherFichiers(w, r, d, http.StatusConflict, i18n.TC(ctx, "sites.files.error.taken"))
		case err != nil:
			log.Printf("sites: dépôt dans le site %d : %v", id, err)
			ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sites.files.error"))
		default:
			ecrireJournal(r, d, "sites.audit.file_added", part.FileName())
			http.Redirect(w, r, "/sites/"+strconv.FormatInt(id, 10)+"/files?f="+strconv.FormatInt(fid, 10), http.StatusSeeOther)
		}
		return
	}
	ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sites.files.error"))
}

// adresseFichiers rend l'adresse de la page n de l'onglet Fichiers.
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
