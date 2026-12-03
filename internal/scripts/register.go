// Package scripts : catalogue de scripts importés depuis un .zip.
package scripts

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"embed"
	"errors"
	"io"
	"log"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabarits embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var pages = ui.Analyser(gabarits, "gabarits/*.html")

// Register monte les routes du paquet.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /scripts", func(w http.ResponseWriter, r *http.Request) { liste(w, r, d, http.StatusOK, "") })
	mux.HandleFunc("POST /scripts", auth.Admin(func(w http.ResponseWriter, r *http.Request) { importerHTTP(w, r, d) }))
	mux.HandleFunc("GET /scripts/{id}", func(w http.ResponseWriter, r *http.Request) { detail(w, r, d) })
	mux.HandleFunc("POST /scripts/{id}/retire", auth.Admin(func(w http.ResponseWriter, r *http.Request) { retirerHTTP(w, r, d) }))
	mux.HandleFunc("GET /scripts/sources/{id}", func(w http.ResponseWriter, r *http.Request) { detailSource(w, r, d) })
	mux.HandleFunc("POST /scripts/sources/{id}/copy", auth.Admin(func(w http.ResponseWriter, r *http.Request) { copierHTTP(w, r, d) }))
}

// ligne est un script de la liste : un script de l'utilisateur, ou un
// élément de source (Element vrai, ID de l'élément, sans état).
type ligne struct {
	ID                                 int64
	Nom, Public, Besoin, Version, Etat string
	Dossier                            string
	Copie                              string // source d'une copie
	Retire                             bool
	Element                            bool
}

// groupe est un dossier de la liste et ses scripts.
type groupe struct {
	Dossier string
	Lignes  []ligne
}

// section est une source active et ses scripts, en lecture seule.
type section struct {
	Nom     string
	Groupes []groupe
}

// vueListe est la donnée de la page liste.
type vueListe struct {
	Mes      []groupe
	Sources  []section
	Retires  bool // les scripts retirés sont affichés
	ARetirer bool // il existe des scripts retirés
}

// grouper range des lignes triées par dossier.
func grouper(l []ligne) []groupe {
	var g []groupe
	for _, x := range l {
		if len(g) == 0 || g[len(g)-1].Dossier != x.Dossier {
			g = append(g, groupe{Dossier: x.Dossier})
		}
		g[len(g)-1].Lignes = append(g[len(g)-1].Lignes, x)
	}
	return g
}

// Clés de traduction des valeurs stockées de l'état et du public.
var (
	clesEtats   = map[string]string{"brouillon": "scripts.state.draft", "publie": "scripts.state.published"}
	clesPublics = map[string]string{"client": "scripts.audience.client", "technicien": "scripts.audience.technician"}
)

// libelle traduit une valeur stockée ; une valeur inconnue est rendue
// telle quelle.
func libelle(langue string, cles map[string]string, v string) string {
	if cle, ok := cles[v]; ok {
		return i18n.T(langue, cle)
	}
	return v
}

// EtatLibelle rend l'état du script dans la langue donnée.
func (l ligne) EtatLibelle(langue string) string { return libelle(langue, clesEtats, l.Etat) }

// PublicLibelle rend le public du script dans la langue donnée.
func (l ligne) PublicLibelle(langue string) string { return libelle(langue, clesPublics, l.Public) }

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	v := vueListe{Retires: r.URL.Query().Get("retired") == "1"}
	mes, err := mesScripts(r.Context(), d)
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
	v.Mes = grouper(gardes)
	if v.Sources, err = scriptsDesSources(r.Context(), d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, pages, "liste", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "scripts.title"), Nav: "scripts", Donnees: v, Message: message})
}

// mesScripts rend les scripts du hub, retirés compris, par dossier puis nom.
func mesScripts(ctx context.Context, d *app.Deps) ([]ligne, error) {
	rows, err := d.DB.QueryContext(ctx,
		`SELECT s.id, s.nom, s.public, s.besoin, s.version, s.etat, s.dossier, IFNULL(so.nom, ''), s.retire_le IS NOT NULL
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
		if err := rows.Scan(&l.ID, &l.Nom, &l.Public, &l.Besoin, &l.Version, &l.Etat, &l.Dossier, &l.Copie, &l.Retire); err != nil {
			return nil, err
		}
		l.Besoin = strings.ReplaceAll(l.Besoin, ",", ", ")
		lignes = append(lignes, l)
	}
	return lignes, rows.Err()
}

// element est un script d'une source active, tel que lu en base.
type element struct {
	ID                                int64
	Source, Chemin, Dossier, Revision string
	Nom, Version, Manifeste, donnees  string
}

// requeteElements lit les scripts présents des sources actives ; les
// sources viennent dans l'ordre de leur page de réglages.
const requeteElements = `SELECT e.id, s.nom, e.chemin, e.revision, IFNULL(e.nom, ''), IFNULL(e.version, ''),
		IFNULL(e.manifeste, ''), IFNULL(e.donnees, '')
	FROM source_elements e JOIN sources s ON s.id = e.source_id
	WHERE s.active = 1 AND e.disparu_le IS NULL AND e.type = 'script'`

func scannerElement(sc interface{ Scan(...any) error }) (element, error) {
	var e element
	err := sc.Scan(&e.ID, &e.Source, &e.Chemin, &e.Revision, &e.Nom, &e.Version, &e.Manifeste, &e.donnees)
	e.Dossier = dossierSource(e.Chemin)
	return e, err
}

// dossierSource rend le dossier d'un script de source d'après son chemin :
// son dossier parent, sans le premier niveau scripts/ (même règle que le
// paquet sources).
func dossierSource(chemin string) string {
	parent := path.Dir(chemin)
	if parent == "." {
		return ""
	}
	premier, reste, _ := strings.Cut(parent, "/")
	if premier == "scripts" || premier == "configs" {
		return reste
	}
	return parent
}

// lireElement rend le script id d'une source active, ErrIntrouvable sinon.
func lireElement(ctx context.Context, d *app.Deps, id int64) (element, error) {
	e, err := scannerElement(d.DB.QueryRowContext(ctx, requeteElements+` AND e.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && e.donnees == "" {
		return element{}, ErrIntrouvable
	}
	return e, err
}

// scriptsDesSources rend une section par source active qui a des
// scripts, groupés par dossier puis nom.
func scriptsDesSources(ctx context.Context, d *app.Deps) ([]section, error) {
	rows, err := d.DB.QueryContext(ctx, requeteElements+` ORDER BY s.officielle DESC, s.nom, s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sections []section
	var lignes []ligne
	fin := func() {
		if len(lignes) > 0 {
			slices.SortStableFunc(lignes, func(a, b ligne) int {
				return cmp.Or(cmp.Compare(a.Dossier, b.Dossier), cmp.Compare(strings.ToLower(a.Nom), strings.ToLower(b.Nom)))
			})
			sections[len(sections)-1].Groupes = grouper(lignes)
		}
		lignes = nil
	}
	for rows.Next() {
		e, err := scannerElement(rows)
		if err != nil {
			return nil, err
		}
		if len(sections) == 0 || sections[len(sections)-1].Nom != e.Source {
			fin()
			sections = append(sections, section{Nom: e.Source})
		}
		l := ligne{ID: e.ID, Nom: e.Nom, Version: e.Version, Dossier: e.Dossier, Element: true}
		if m, err := LireManifeste([]byte(e.Manifeste)); err == nil {
			l.Public, l.Besoin = m.Public, strings.Join(m.Besoin, ", ")
		}
		lignes = append(lignes, l)
	}
	fin()
	return sections, rows.Err()
}

func importerHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	// Lecture en mémoire, bornée : ni fichier temporaire, ni /tmp.
	r.Body = http.MaxBytesReader(w, r.Body, TailleMaxArchive+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		liste(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.no_archive"))
		return
	}
	var archive []byte
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			liste(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.too_large"))
			return
		}
		if part.FormName() != "archive" {
			continue
		}
		var b bytes.Buffer
		n, err := io.Copy(&b, io.LimitReader(part, TailleMaxArchive+1))
		if err != nil || n > TailleMaxArchive {
			liste(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.too_large"))
			return
		}
		archive = b.Bytes()
		break
	}
	if len(archive) == 0 {
		liste(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.no_archive"))
		return
	}
	u := app.UtilisateurDe(r.Context())
	id, err := Importer(r.Context(), d, bytes.NewReader(archive), int64(len(archive)), u.ID)
	var ea *ErrArchive
	switch {
	case errors.Is(err, ErrExiste):
		liste(w, r, d, http.StatusConflict, i18n.TC(r.Context(), "scripts.error.exists"))
		return
	case errors.As(err, &ea):
		liste(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.refused", strings.ReplaceAll(ea.Error(), "\n", " ; ")))
		return
	case err != nil && id == 0:
		erreurInterne(w, r, err)
		return
	case err != nil:
		log.Printf("scripts: journal : %v", err)
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// fiche est la donnée de la page détail. Source n'est rempli que pour un
// élément de source.
type fiche struct {
	Script    ligne
	Manifeste Manifeste
	Source    *element
}

func detail(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	var f fiche
	var manifeste string
	err = d.DB.QueryRowContext(r.Context(),
		`SELECT s.id, s.nom, s.public, s.besoin, s.version, s.etat, s.manifeste, s.dossier, IFNULL(so.nom, ''), s.retire_le IS NOT NULL
		 FROM scripts s
		 LEFT JOIN source_elements e ON e.id = s.source_element_id
		 LEFT JOIN sources so ON so.id = e.source_id
		 WHERE s.id = ?`, id).
		Scan(&f.Script.ID, &f.Script.Nom, &f.Script.Public, &f.Script.Besoin, &f.Script.Version, &f.Script.Etat, &manifeste,
			&f.Script.Dossier, &f.Script.Copie, &f.Script.Retire)
	if errors.Is(err, sql.ErrNoRows) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	f.Script.Besoin = strings.ReplaceAll(f.Script.Besoin, ",", ", ")
	if f.Manifeste, err = LireManifeste([]byte(manifeste)); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, pages, "detail", ui.Page{Titre: f.Script.Nom, Nav: "scripts", Donnees: f})
}

// detailSource rend la fiche d'un script d'une source active.
func detailSource(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	afficherSource(w, r, d, id, http.StatusOK, "")
}

func afficherSource(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, code int, message string) {
	e, err := lireElement(r.Context(), d, id)
	if errors.Is(err, ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	f := fiche{Source: &e}
	if f.Manifeste, err = LireManifeste([]byte(e.Manifeste)); err != nil {
		erreurInterne(w, r, err)
		return
	}
	f.Script = ligne{ID: e.ID, Nom: f.Manifeste.Nom, Public: f.Manifeste.Public, Besoin: strings.Join(f.Manifeste.Besoin, ", "),
		Version: e.Version, Dossier: e.Dossier, Element: true}
	ui.Afficher(w, r, pages, "detail", ui.Page{Code: code, Titre: f.Script.Nom, Nav: "scripts", Donnees: f, Message: message})
}

// copierHTTP copie un script de source dans les scripts du hub.
func copierHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	nouveau, err := CopierSource(r.Context(), d, id, app.UtilisateurDe(r.Context()).ID)
	var ea *ErrArchive
	switch {
	case errors.Is(err, ErrIntrouvable):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	case errors.Is(err, ErrExiste):
		afficherSource(w, r, d, id, http.StatusConflict, i18n.TC(r.Context(), "scripts.error.exists"))
		return
	case errors.As(err, &ea):
		afficherSource(w, r, d, id, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.refused", strings.ReplaceAll(ea.Error(), "\n", " ; ")))
		return
	case err != nil && nouveau == 0:
		erreurInterne(w, r, err)
		return
	case err != nil:
		log.Printf("scripts: journal : %v", err)
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(nouveau, 10), http.StatusSeeOther)
}

// retirerHTTP retire un script du catalogue ; sa ligne et son archive
// restent.
func retirerHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	var nom, version string
	err = d.DB.QueryRowContext(r.Context(), `SELECT nom, version FROM scripts WHERE id = ?`, id).Scan(&nom, &version)
	if errors.Is(err, sql.ErrNoRows) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	res, err := d.DB.ExecContext(r.Context(), `UPDATE scripts SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		u := app.UtilisateurDe(r.Context())
		if err := journal.Ecrire(r.Context(), d.DB, &u.ID, u.Nom, nil, "scripts.audit.retired", nom+" "+version); err != nil {
			log.Printf("scripts: journal : %v", err)
		}
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("scripts: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
