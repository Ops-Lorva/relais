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
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabarits embed.FS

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
	ui.Afficher(w, r, pages, "liste", ui.Page{Code: code, Titre: "Scripts", Nav: "scripts", Donnees: lignes, Message: message})
}

func importerHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	// Lecture en mémoire, bornée : ni fichier temporaire, ni /tmp.
	r.Body = http.MaxBytesReader(w, r.Body, TailleMaxArchive+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		liste(w, r, d, http.StatusBadRequest, "Archive absente")
		return
	}
	var archive []byte
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			liste(w, r, d, http.StatusBadRequest, "Archive de plus de 20 Mio")
			return
		}
		if part.FormName() != "archive" {
			continue
		}
		var b bytes.Buffer
		n, err := io.Copy(&b, io.LimitReader(part, TailleMaxArchive+1))
		if err != nil || n > TailleMaxArchive {
			liste(w, r, d, http.StatusBadRequest, "Archive de plus de 20 Mio")
			return
		}
		archive = b.Bytes()
		break
	}
	if len(archive) == 0 {
		liste(w, r, d, http.StatusBadRequest, "Archive absente")
		return
	}
	u := app.UtilisateurDe(r.Context())
	id, err := Importer(r.Context(), d, bytes.NewReader(archive), int64(len(archive)), u.ID)
	var ea *ErrArchive
	switch {
	case errors.Is(err, ErrExiste):
		liste(w, r, d, http.StatusConflict, "Ce script existe déjà dans cette version")
		return
	case errors.As(err, &ea):
		liste(w, r, d, http.StatusBadRequest, strings.ReplaceAll(ea.Error(), "\n", " ; "))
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
		ui.Erreur(w, r, http.StatusNotFound, "Script introuvable")
		return
	}
	var f fiche
	var manifeste string
	err = d.DB.QueryRowContext(r.Context(),
		`SELECT id, nom, public, besoin, version, etat, manifeste FROM scripts WHERE id = ?`, id).
		Scan(&f.Script.ID, &f.Script.Nom, &f.Script.Public, &f.Script.Besoin, &f.Script.Version, &f.Script.Etat, &manifeste)
	if errors.Is(err, sql.ErrNoRows) {
		ui.Erreur(w, r, http.StatusNotFound, "Script introuvable")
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
	ui.Erreur(w, r, http.StatusInternalServerError, "Erreur interne")
}
