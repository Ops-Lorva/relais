package web

import (
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// dossiersFichiers : echange/ (envoi et téléchargement), depots/ et
// captures/ (téléchargement).
var dossiersFichiers = []string{"echange", "depots", "captures"}

func monterFichiers(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /fichiers", technicien(a.pageFichiers))
	mux.HandleFunc("GET /fichiers/{dossier}/{nom}", technicien(a.telecharger))
	mux.HandleFunc("POST /fichiers/echange", technicien(a.deposer))
}

type dossierListe struct {
	Nom      string
	Fichiers []fichierListe
	Erreur   bool
}

type fichierListe struct{ Nom, Taille string }

func (a *appli) pageFichiers(w http.ResponseWriter, r *http.Request, id local.Identite) {
	a.afficherFichiers(w, r, http.StatusOK, "")
}

func (a *appli) afficherFichiers(w http.ResponseWriter, r *http.Request, code int, message string) {
	var l []dossierListe
	for _, d := range dossiersFichiers {
		f, err := a.s.Fichiers(d)
		if err != nil {
			log.Printf("fichiers %s : %v", d, err)
		}
		dl := dossierListe{Nom: d, Erreur: err != nil}
		for _, x := range f {
			dl.Fichiers = append(dl.Fichiers, fichierListe{x.Nom, octets(x.Taille)})
		}
		l = append(l, dl)
	}
	a.afficher(w, r, "fichiers", Page{Titre: "box.files.title", Nav: "fichiers", Donnees: l, Message: message, Erreur: message != "", Code: code})
}

func (a *appli) telecharger(w http.ResponseWriter, r *http.Request, id local.Identite) {
	dossier, nom := r.PathValue("dossier"), r.PathValue("nom")
	if !connu(dossier) || nom == "" || local.NomAssaini(nom) != nom {
		http.NotFound(w, r)
		return
	}
	rc, f, err := a.s.OuvrirFichier(dossier, nom)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer rc.Close()
	a.s.Journal(id, "fichier.telecharger", dossier+"/"+nom)
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Nom}))
	if f.Taille > 0 {
		h.Set("Content-Length", strconv.FormatInt(f.Taille, 10))
	}
	io.Copy(w, rc)
}

// deposer reçoit un fichier dans echange/, lu au fil de l'envoi sans
// tout garder en mémoire.
func (a *appli) deposer(w http.ResponseWriter, r *http.Request, id local.Identite) {
	mr, err := r.MultipartReader()
	if err != nil {
		a.afficherFichiers(w, r, http.StatusBadRequest, i18n.T(langueDe(r), "box.files.error.upload"))
		return
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			a.afficherFichiers(w, r, http.StatusBadRequest, i18n.T(langueDe(r), "box.files.error.upload"))
			return
		}
		if part.FormName() != "fichier" {
			continue
		}
		if part.FileName() == "" {
			a.afficherFichiers(w, r, http.StatusBadRequest, i18n.T(langueDe(r), "box.files.error.name"))
			return
		}
		nom := local.NomAssaini(part.FileName())
		_, err = a.s.DeposerFichier(id, nom, part)
		switch {
		case errors.Is(err, local.ErrExiste):
			a.afficherFichiers(w, r, http.StatusConflict, i18n.T(langueDe(r), "box.files.error.exists", nom))
		case err != nil:
			a.afficherFichiers(w, r, http.StatusInternalServerError, i18n.T(langueDe(r), "box.files.error.write", err.Error()))
		default:
			http.Redirect(w, r, "/fichiers", http.StatusSeeOther)
		}
		return
	}
}

func connu(dossier string) bool {
	for _, d := range dossiersFichiers {
		if d == dossier {
			return true
		}
	}
	return false
}
