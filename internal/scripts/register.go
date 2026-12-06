// Package scripts : catalogue de scripts importés depuis un .zip.
package scripts

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/rangement"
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

// element est un script d'une source active, tel que lu en base.
type element struct {
	ID, SourceID                      int64
	Source, Chemin, Dossier, Revision string
	Nom, Version, Manifeste, donnees  string
}

// requeteElements lit les scripts présents des sources actives ; les
// sources viennent dans l'ordre de leur page de réglages.
const requeteElements = `SELECT e.id, s.id, s.nom, e.chemin, e.revision, IFNULL(e.nom, ''), IFNULL(e.version, ''),
		IFNULL(e.manifeste, ''), IFNULL(e.donnees, '')
	FROM source_elements e JOIN sources s ON s.id = e.source_id
	WHERE s.active = 1 AND e.disparu_le IS NULL AND e.type = 'script'`

func scannerElement(sc interface{ Scan(...any) error }) (element, error) {
	var e element
	err := sc.Scan(&e.ID, &e.SourceID, &e.Source, &e.Chemin, &e.Revision, &e.Nom, &e.Version, &e.Manifeste, &e.donnees)
	e.Dossier = rangement.Dossier(e.Chemin)
	return e, err
}

// lireElement rend le script id d'une source active, ErrIntrouvable sinon.
func lireElement(ctx context.Context, d *app.Deps, id int64) (element, error) {
	e, err := scannerElement(d.DB.QueryRowContext(ctx, requeteElements+` AND e.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && e.donnees == "" {
		return element{}, ErrIntrouvable
	}
	return e, err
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
		liste(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.refused", strings.ReplaceAll(Erreurs.Traduire(i18n.LangueDe(r.Context()), ea.Error()), "\n", " ; ")))
		return
	case err != nil && id == 0:
		erreurInterne(w, r, err)
		return
	case err != nil:
		log.Printf("scripts: journal : %v", err)
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// vueDetail est la donnée de la page détail. Source n'est rempli que pour
// un élément de source.
type vueDetail struct {
	Script    ligne
	Manifeste Manifeste
	Source    *element
	// Retour : la liste, au dossier du script ; Origine, son libellé.
	Retour, Origine string
	// Publication : signature et publications d'un script du hub (nil pour
	// un élément de source).
	Publication *publication.EtatScript
	// Lancer : nil si le script ne se lance pas (non signé, retiré).
	Lancer     *lancerSur
	Executions []execution
}

// execution est une exécution récente du script, sur un boîtier visible.
type execution struct {
	ID, Boitier, Connexion, Par, Etat string
	BoitierID, Debut                  int64
}

// executionsMax borne les exécutions listées sur la fiche d'un script.
const executionsMax = 20

// executionsDe rend les dernières exécutions du script id sur les
// boîtiers visibles par u.
func executionsDe(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) ([]execution, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	rows, err := d.DB.QueryContext(ctx, `SELECT x.id, x.boitier_id, IFNULL(b.nom, ''), IFNULL(x.connexion, ''),
		IFNULL(u.nom, IFNULL(x.technicien, '')), x.etat, IFNULL(x.debut, 0)
		FROM executions x JOIN boitiers b ON b.id = x.boitier_id LEFT JOIN utilisateurs u ON u.id = x.lance_par
		WHERE x.script_id = ? AND `+filtre+` ORDER BY IFNULL(x.debut, 0) DESC, x.rowid DESC LIMIT `+strconv.Itoa(executionsMax),
		append([]any{id}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []execution
	for rows.Next() {
		var e execution
		if err := rows.Scan(&e.ID, &e.BoitierID, &e.Boitier, &e.Connexion, &e.Par, &e.Etat, &e.Debut); err != nil {
			return nil, err
		}
		if _, nom, ok := strings.Cut(e.Connexion, ":"); ok {
			e.Connexion = nom
		}
		l = append(l, e)
	}
	return l, rows.Err()
}

// retourDe rend l'adresse de la liste au dossier du script et le libellé
// de son emplacement.
func retourDe(r *http.Request, f vueDetail) (string, string) {
	e := emplacement{Racine: racineDe(f.Script), Chemin: f.Script.Dossier}
	return e.lien(false), f.Script.Origine(i18n.LangueDe(r.Context()))
}

func detail(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "scripts.error.not_found"))
		return
	}
	ctx := r.Context()
	var f vueDetail
	var manifeste string
	err = d.DB.QueryRowContext(ctx,
		`SELECT s.id, s.nom, s.public, s.besoin, s.version, s.etat, s.manifeste, s.dossier, IFNULL(so.nom, ''), s.retire_le IS NOT NULL
		 FROM scripts s
		 LEFT JOIN source_elements e ON e.id = s.source_element_id
		 LEFT JOIN sources so ON so.id = e.source_id
		 WHERE s.id = ?`, id).
		Scan(&f.Script.ID, &f.Script.Nom, &f.Script.Public, &f.Script.Besoin, &f.Script.Version, &f.Script.Etat, &manifeste,
			&f.Script.Dossier, &f.Script.Copie, &f.Script.Retire)
	if errors.Is(err, sql.ErrNoRows) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "scripts.error.not_found"))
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
	etat, err := publication.Etat(ctx, d, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	f.Publication = &etat
	u := app.UtilisateurDe(ctx)
	if etat.Signe && !f.Script.Retire {
		f.Lancer = &lancerSur{ID: id}
		if f.Lancer.Boitiers, err = boitiersEnLigne(ctx, d, u); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	if f.Executions, err = executionsDe(ctx, d, u, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	f.Retour, f.Origine = retourDe(r, f)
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
	f := vueDetail{Source: &e}
	if f.Manifeste, err = LireManifeste([]byte(e.Manifeste)); err != nil {
		erreurInterne(w, r, err)
		return
	}
	f.Script = ligne{ID: e.ID, Nom: f.Manifeste.Nom, Public: f.Manifeste.Public, Besoin: strings.Join(f.Manifeste.Besoin, ", "),
		Version: e.Version, Dossier: e.Dossier, Element: true, SourceID: e.SourceID, Source: e.Source}
	f.Retour, f.Origine = retourDe(r, f)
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
		afficherSource(w, r, d, id, http.StatusBadRequest, i18n.TC(r.Context(), "scripts.error.refused", strings.ReplaceAll(Erreurs.Traduire(i18n.LangueDe(r.Context()), ea.Error()), "\n", " ; ")))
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
		// Un script retiré quitte la liste des boîtiers.
		publication.Pousser(r.Context(), d)
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("scripts: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
