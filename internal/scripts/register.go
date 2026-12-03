// Package scripts : catalogue de scripts importés depuis un .zip.
package scripts

import (
	"bytes"
	"database/sql"
	"embed"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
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
}

// ligne est un script de la liste.
type ligne struct {
	ID                                 int64
	Nom, Public, Besoin, Version, Etat string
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
	rows, err := d.DB.QueryContext(r.Context(),
		`SELECT id, nom, public, besoin, version, etat FROM scripts ORDER BY nom COLLATE NOCASE, importe_le DESC`)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer rows.Close()
	var lignes []ligne
	for rows.Next() {
		var l ligne
		if err := rows.Scan(&l.ID, &l.Nom, &l.Public, &l.Besoin, &l.Version, &l.Etat); err != nil {
			erreurInterne(w, r, err)
			return
		}
		l.Besoin = strings.ReplaceAll(l.Besoin, ",", ", ")
		lignes = append(lignes, l)
	}
	if err := rows.Err(); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, pages, "liste", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "scripts.title"), Nav: "scripts", Donnees: lignes, Message: message})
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

// fiche est la donnée de la page détail.
type fiche struct {
	Script    ligne
	Manifeste Manifeste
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
		`SELECT id, nom, public, besoin, version, etat, manifeste FROM scripts WHERE id = ?`, id).
		Scan(&f.Script.ID, &f.Script.Nom, &f.Script.Public, &f.Script.Besoin, &f.Script.Version, &f.Script.Etat, &manifeste)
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

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("scripts: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
