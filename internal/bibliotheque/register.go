// Package bibliotheque : bibliothèque de fichiers en dossiers, chiffrée sur
// disque. Les envois sont lus et chiffrés en flux : la mémoire du hub ne
// dépend pas de la taille du fichier.
package bibliotheque

import (
	"context"
	"embed"
	"errors"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// margeMultipart borne ce qu'un envoi porte en plus du fichier : en-têtes
// des parties et champs du formulaire.
const margeMultipart = 1 << 20

// champMax borne la valeur d'un champ texte du formulaire d'envoi.
const champMax = 4096

// Register monte les routes du paquet.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /library", func(w http.ResponseWriter, r *http.Request) { pageBibliotheque(w, r, d) })
	mux.HandleFunc("POST /library/folders", auth.Admin(func(w http.ResponseWriter, r *http.Request) { creerDossier(w, r, d) }))
	mux.HandleFunc("POST /library/folders/{id}/rename", auth.Admin(func(w http.ResponseWriter, r *http.Request) { renommer(w, r, d) }))
	mux.HandleFunc("POST /library/folders/{id}/move", auth.Admin(func(w http.ResponseWriter, r *http.Request) { deplacer(w, r, d) }))
	mux.HandleFunc("POST /library/files", auth.Admin(func(w http.ResponseWriter, r *http.Request) { envoyer(w, r, d) }))
	mux.HandleFunc("GET /library/files/{id}", func(w http.ResponseWriter, r *http.Request) { pageFichier(w, r, d) })
	mux.HandleFunc("POST /library/files/{id}", auth.Admin(func(w http.ResponseWriter, r *http.Request) { modifierFichier(w, r, d) }))
	mux.HandleFunc("POST /library/files/{id}/move", auth.Admin(func(w http.ResponseWriter, r *http.Request) { deplacerFi(w, r, d) }))
	mux.HandleFunc("GET /library/files/{id}/download", func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) })
}

// vueBibliotheque est la donnée de la page bibliotheque.
type vueBibliotheque struct {
	Arbre    []Noeud
	Fil      []Noeud
	Courant  *Noeud
	Parents  []Noeud // destinations possibles du dossier courant
	Fichiers []Fichier
	Types    []choixType
	Stockage Stockage
	Disque   bool
}

// vueFichier est la donnée de la page fichier.
type vueFichier struct {
	Fichier  *Fichier
	Fil      []Noeud
	Dossiers []Noeud
	Types    []choixType
}

// echec traduit une erreur métier en code HTTP et message affiché, dans
// la langue de ctx.
func echec(ctx context.Context, err error) (int, string) {
	var lecture errLecture
	var tropGros *http.MaxBytesError
	switch {
	case errors.Is(err, errTropGros), errors.As(err, &tropGros):
		return http.StatusRequestEntityTooLarge, i18n.TC(ctx, "library.error.too_large")
	case errors.Is(err, errDoublon):
		return http.StatusConflict, i18n.TC(ctx, "library.error.name_taken")
	case errors.Is(err, errDeplacement):
		return http.StatusConflict, i18n.TC(ctx, "library.error.move")
	case errors.Is(err, errNom):
		return http.StatusBadRequest, i18n.TC(ctx, "library.error.name")
	case errors.Is(err, errType):
		return http.StatusBadRequest, i18n.TC(ctx, "library.error.type")
	case errors.Is(err, errIntrouvable):
		return http.StatusNotFound, i18n.TC(ctx, "library.error.not_found")
	case errors.As(err, &lecture):
		return http.StatusBadRequest, i18n.TC(ctx, "library.error.interrupted")
	}
	log.Printf("bibliotheque: %v", err)
	return http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal")
}

// introuvable rend la page 404.
func introuvable(w http.ResponseWriter, r *http.Request) {
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "library.error.not_found"))
}

// parametre lit un identifiant ; vide ou absent rend nil.
func parametre(v string) (*int64, bool) {
	if v == "" {
		return nil, true
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return nil, false
	}
	return &id, true
}

func idChemin(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := parametre(r.PathValue("id"))
	if !ok || id == nil {
		introuvable(w, r)
		return 0, false
	}
	return *id, true
}

func pageBibliotheque(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := parametre(r.URL.Query().Get("folder"))
	if !ok {
		introuvable(w, r)
		return
	}
	var courant int64
	if id != nil {
		courant = *id
	}
	afficherDossier(w, r, d, courant, http.StatusOK, "")
}

// afficherDossier rend la page du dossier courant (0 = racine) avec le
// code HTTP et le message voulus.
func afficherDossier(w http.ResponseWriter, r *http.Request, d *app.Deps, courant int64, code int, message string) {
	ctx := r.Context()
	liste, err := arbre(ctx, d, courant)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueBibliotheque{Arbre: liste, Types: choixTypes()}
	v.Stockage, v.Disque = stockage(d)
	if courant != 0 {
		v.Fil = fil(liste, courant)
		if len(v.Fil) == 0 {
			introuvable(w, r)
			return
		}
		v.Courant = &v.Fil[len(v.Fil)-1]
		exclus := descendants(liste, courant)
		for _, n := range liste {
			if !exclus[n.ID] {
				v.Parents = append(v.Parents, n)
			}
		}
		if v.Fichiers, err = fichiersDuDossier(ctx, d, courant); err != nil {
			erreur(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, gabarits, "bibliotheque", ui.Page{Code: code, Titre: i18n.TC(ctx, "library.title"), Nav: "bibliotheque", Donnees: v, Message: message})
}

func erreur(w http.ResponseWriter, r *http.Request, err error) {
	code, message := echec(r.Context(), err)
	ui.Erreur(w, r, code, message)
}

// dossierRetour lit le dossier où revenir après une action.
func dossierRetour(v string) int64 {
	if id, ok := parametre(v); ok && id != nil {
		return *id
	}
	return 0
}

func versDossier(w http.ResponseWriter, r *http.Request, id int64) {
	cible := "/library"
	if id != 0 {
		cible += "?folder=" + strconv.FormatInt(id, 10)
	}
	http.Redirect(w, r, cible, http.StatusSeeOther)
}

// echecDossier réaffiche le dossier courant avec le message de l'erreur.
func echecDossier(w http.ResponseWriter, r *http.Request, d *app.Deps, courant int64, err error) {
	code, message := echec(r.Context(), err)
	if code == http.StatusInternalServerError || code == http.StatusNotFound {
		ui.Erreur(w, r, code, message)
		return
	}
	afficherDossier(w, r, d, courant, code, message)
}

func creerDossier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	parent, ok := parametre(r.PostFormValue("parent"))
	if !ok {
		introuvable(w, r)
		return
	}
	retour := dossierRetour(r.PostFormValue("parent"))
	id, err := CreerDossier(r.Context(), d, parent, r.PostFormValue("nom"))
	if err != nil {
		echecDossier(w, r, d, retour, err)
		return
	}
	versDossier(w, r, id)
}

func renommer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	if err := renommerDossier(r.Context(), d, id, r.PostFormValue("nom")); err != nil {
		echecDossier(w, r, d, id, err)
		return
	}
	versDossier(w, r, id)
}

func deplacer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	parent, ok := parametre(r.PostFormValue("parent"))
	if !ok {
		introuvable(w, r)
		return
	}
	if err := deplacerDossier(r.Context(), d, id, parent); err != nil {
		echecDossier(w, r, d, id, err)
		return
	}
	versDossier(w, r, id)
}

// envoyer lit le formulaire d'envoi partie par partie, sans jamais le
// mettre en mémoire ni sur disque en clair : les champs dossier et type
// précèdent le fichier, qui est chiffré à mesure qu'il arrive.
func envoyer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	u := app.UtilisateurDe(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, d.Cfg.TailleMaxEnvoi+margeMultipart)
	mr, err := r.MultipartReader()
	if err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(r.Context(), "library.error.form"))
		return
	}
	var dossierID int64
	var m meta
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			echecDossier(w, r, d, dossierID, errLecture{err})
			return
		}
		if part.FormName() == "fichier" {
			if dossierID == 0 {
				introuvable(w, r)
				return
			}
			if _, err := ajouter(r.Context(), d, dossierID, part.FileName(), part, u.ID, m); err != nil {
				echecDossier(w, r, d, dossierID, err)
				return
			}
			versDossier(w, r, dossierID)
			return
		}
		valeur, err := champ(part)
		if err != nil {
			echecDossier(w, r, d, dossierID, err)
			return
		}
		switch part.FormName() {
		case "dossier":
			dossierID = dossierRetour(valeur)
		case "type":
			m.Type = valeur
		case "compatibilite":
			m.Compatibilite = valeur
		}
	}
	echecDossier(w, r, d, dossierID, errLecture{errors.New("aucun fichier")})
}

// champ lit la valeur d'un champ texte, bornée à champMax octets.
func champ(p *multipart.Part) (string, error) {
	b, err := io.ReadAll(io.LimitReader(p, champMax+1))
	if err != nil {
		return "", errLecture{err}
	}
	if len(b) > champMax {
		return "", errLecture{errors.New("champ trop long")}
	}
	return strings.TrimSpace(string(b)), nil
}

func pageFichier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	afficherFichier(w, r, d, id, http.StatusOK, "")
}

func afficherFichier(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, code int, message string) {
	ctx := r.Context()
	f, err := lireFichier(ctx, d, id)
	if err != nil {
		erreur(w, r, err)
		return
	}
	liste, err := arbre(ctx, d, f.DossierID)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueFichier{Fichier: f, Fil: fil(liste, f.DossierID), Dossiers: liste, Types: choixTypes()}
	ui.Afficher(w, r, gabarits, "fichier", ui.Page{Code: code, Titre: f.Nom, Nav: "bibliotheque", Donnees: v, Message: message})
}

// echecFichier réaffiche la page du fichier avec le message de l'erreur.
func echecFichier(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, err error) {
	code, message := echec(r.Context(), err)
	if code == http.StatusInternalServerError || code == http.StatusNotFound {
		ui.Erreur(w, r, code, message)
		return
	}
	afficherFichier(w, r, d, id, code, message)
}

func modifierFichier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	m := meta{
		Type:          r.PostFormValue("type"),
		Compatibilite: strings.TrimSpace(r.PostFormValue("compatibilite")),
		Notes:         strings.TrimSpace(r.PostFormValue("notes")),
	}
	if err := modifierMeta(r.Context(), d, id, m); err != nil {
		echecFichier(w, r, d, id, err)
		return
	}
	http.Redirect(w, r, "/library/files/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func deplacerFi(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	dossier, ok := parametre(r.PostFormValue("dossier"))
	if !ok || dossier == nil {
		introuvable(w, r)
		return
	}
	if err := deplacerFichier(r.Context(), d, id, *dossier); err != nil {
		echecFichier(w, r, d, id, err)
		return
	}
	http.Redirect(w, r, "/library/files/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// telecharger rend le fichier déchiffré en flux.
func telecharger(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	f, err := lireFichier(ctx, d, id)
	if err != nil {
		erreur(w, r, err)
		return
	}
	clair, src, err := f.ouvrir(d)
	if err != nil {
		erreur(w, r, err)
		return
	}
	defer src.Close()
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.downloaded", f.Nom); err != nil {
		erreur(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Nom}))
	w.Header().Set("Content-Length", strconv.FormatInt(f.Taille, 10))
	if _, err := io.Copy(w, clair); err != nil {
		// Les en-têtes sont partis : la coupure suffit à signaler l'échec.
		log.Printf("bibliotheque: téléchargement de %d : %v", f.ID, err)
	}
}
