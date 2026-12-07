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
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/transferts"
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

// Register monte les routes du paquet et abonne les transferts aux
// réponses des boîtiers.
func Register(mux *http.ServeMux, d *app.Deps) {
	transferts.Brancher(d)
	mux.HandleFunc("GET /library", func(w http.ResponseWriter, r *http.Request) { pageBibliotheque(w, r, d) })
	mux.HandleFunc("POST /library/folders", gerer(func(w http.ResponseWriter, r *http.Request) { creerDossier(w, r, d) }))
	mux.HandleFunc("POST /library/folders/{id}/rename", gerer(func(w http.ResponseWriter, r *http.Request) { renommer(w, r, d) }))
	mux.HandleFunc("POST /library/folders/{id}/move", gerer(func(w http.ResponseWriter, r *http.Request) { deplacer(w, r, d) }))
	mux.HandleFunc("POST /library/move", gerer(func(w http.ResponseWriter, r *http.Request) { deplacerGlisse(w, r, d) }))
	mux.HandleFunc("POST /library/folders/{id}/results", gerer(func(w http.ResponseWriter, r *http.Request) { reglerResultatsIci(w, r, d) }))
	mux.HandleFunc("POST /library/folders/{id}/delete", gerer(func(w http.ResponseWriter, r *http.Request) { supprimer(w, r, d) }))
	mux.HandleFunc("POST /library/files", auth.ElevationSiJeton(d, func(w http.ResponseWriter, r *http.Request) { envoyer(w, r, d) }))
	mux.HandleFunc("GET /library/files/{id}", func(w http.ResponseWriter, r *http.Request) { pageFichier(w, r, d) })
	mux.HandleFunc("POST /library/files/{id}", gerer(func(w http.ResponseWriter, r *http.Request) { modifierFichier(w, r, d) }))
	mux.HandleFunc("POST /library/files/{id}/move", gerer(func(w http.ResponseWriter, r *http.Request) { deplacerFi(w, r, d) }))
	mux.HandleFunc("GET /library/files/{id}/download", siSensible(d, func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) }))
	// Un fichier sensible se télécharge par un formulaire POST, qui porte
	// le jeton d'élévation dans son corps.
	mux.HandleFunc("POST /library/files/{id}/download", siSensible(d, func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) }))
	mux.HandleFunc("POST /library/files/{id}/send", siSensible(d, func(w http.ResponseWriter, r *http.Request) { envoyerVers(w, r, d) }))
	// Les fichiers des sources se voient dans Scripts › Fichiers ; leurs
	// anciennes adresses dans la bibliothèque y mènent.
	mux.HandleFunc("GET /scripts/files", func(w http.ResponseWriter, r *http.Request) { pageFichiersSources(w, r, d) })
	mux.HandleFunc("GET /scripts/files/{id}", func(w http.ResponseWriter, r *http.Request) { pageElement(w, r, d) })
	mux.HandleFunc("GET /scripts/files/{id}/download", func(w http.ResponseWriter, r *http.Request) { telechargerElement(w, r, d) })
	mux.HandleFunc("POST /scripts/files/{id}/copy", auth.Droit(func(w http.ResponseWriter, r *http.Request) { copierElement(w, r, d) }, droits.ScriptsGerer))
	mux.HandleFunc("GET /library/sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idChemin(w, r); ok {
			http.Redirect(w, r, "/scripts/files/"+strconv.FormatInt(id, 10), http.StatusMovedPermanently)
		}
	})
	mux.HandleFunc("POST /library/sources/{id}/copy", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idChemin(w, r); ok {
			http.Redirect(w, r, "/scripts/files/"+strconv.FormatInt(id, 10)+"/copy", http.StatusPermanentRedirect)
		}
	})
}

// siSensible passe h sous auth.ExigerElevation quand le fichier {id} est
// rangé dans un dossier sensible ; un fichier invisible ou inconnu suit
// le chemin ordinaire (404 rendu par h).
func siSensible(d *app.Deps, h http.HandlerFunc) http.HandlerFunc {
	eleve := auth.ExigerElevation(d, h)
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parametre(r.PathValue("id"))
		if !ok || id == nil {
			h(w, r)
			return
		}
		ctx := r.Context()
		if FichierVisible(ctx, d, app.UtilisateurDe(ctx), *id) != nil {
			h(w, r)
			return
		}
		sensible, err := Sensible(ctx, d, *id)
		switch {
		case err != nil:
			erreur(w, r, err)
		case sensible:
			eleve(w, r)
		default:
			h(w, r)
		}
	}
}

// AvecEmpreintes dit si la liste a une colonne MD5.
func (v vueBibliotheque) AvecEmpreintes() bool { return avecEmpreintes(v.Fichiers) }

// vueBibliotheque est la donnée de la page bibliotheque.
type vueBibliotheque struct {
	Arbre     []Noeud // dossiers de la bibliothèque
	Fil       []Noeud
	Courant   *Noeud
	Parents   []Noeud // destinations possibles du dossier courant
	Resultats bool    // le dossier courant reçoit les dépôts « bibliotheque » des scripts
	Deposer   bool    // l'utilisateur peut déposer dans le dossier courant
	Fichiers  []Fichier
	Types     []choixType
	Stockage  Stockage
	Disque    bool
	Sel       *panneauFichier // fichier ouvert par ?sel=
	Sensible  bool            // dossier courant sensible : dépôt et suppression sous élévation
	Q         string          // recherche par nom dans le dossier courant
}

// panneauFichier est le panneau d'un fichier du dossier courant.
type panneauFichier struct {
	Fichier   Fichier
	Fermer    string
	Presences []transferts.Presence
	Cibles    []cible
	Durees    []int
	Sensible  bool
	Dossiers  []Noeud // destinations du déplacement (admin)
}

// vueFichier est la donnée de la page fichier.
type vueFichier struct {
	Fichier   *Fichier
	Fil       []Noeud
	Dossiers  []Noeud
	Types     []choixType
	Presences []transferts.Presence // état du fichier sur les boîtiers visibles
	Cibles    []cible               // boîtiers visibles en ligne
	Durees    []int                 // fenêtres de service proposées, en heures
	Sensible  bool                  // téléchargement et envoi sous élévation
}

// cible est un boîtier vers lequel envoyer un fichier.
type cible struct {
	ID  int64
	Nom string
}

// durees sont les fenêtres de service proposées, en heures.
var durees = []int{2, 8, 24}

// echec traduit une erreur métier en code HTTP et message affiché, dans
// la langue de ctx.
func echec(ctx context.Context, err error) (int, string) {
	var lecture errLecture
	var tropGros *http.MaxBytesError
	var nonVide errNonVide
	switch {
	case errors.As(err, &nonVide):
		langue := i18n.LangueDe(ctx)
		return http.StatusConflict, i18n.TC(ctx, "library.error.not_empty",
			i18n.TN(langue, "library.count.files", nonVide.Fichiers), i18n.TN(langue, "library.count.folders", nonVide.Dossiers))
	case errors.Is(err, errTropGros), errors.As(err, &tropGros):
		return http.StatusRequestEntityTooLarge, i18n.TC(ctx, "library.error.too_large")
	case errors.Is(err, errDoublon):
		return http.StatusConflict, i18n.TC(ctx, "library.error.name_taken")
	case errors.Is(err, errRacine):
		return http.StatusConflict, i18n.TC(ctx, "library.error.site_root")
	case errors.Is(err, errAutreSite):
		return http.StatusConflict, i18n.TC(ctx, "library.error.other_site")
	case errors.Is(err, errResultatsSite):
		return http.StatusConflict, i18n.TC(ctx, "library.error.results_site")
	case errors.Is(err, errDeplacement):
		return http.StatusConflict, i18n.TC(ctx, "library.error.move")
	case errors.Is(err, errSortieSensible):
		return http.StatusConflict, i18n.TC(ctx, "library.error.sensitive_move")
	case errors.Is(err, errElevation):
		return http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden")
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
	if v := r.URL.Query().Get("source"); v != "" {
		versFichiersSources(w, r, v)
		return
	}
	if v := r.URL.Query().Get("site"); v != "" {
		versFichiersDuSite(w, r, v)
		return
	}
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
	liste, err := arbre(ctx, d, app.UtilisateurDe(ctx), courant)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueBibliotheque{Types: choixTypes()}
	for _, n := range liste {
		if n.SiteID == 0 {
			v.Arbre = append(v.Arbre, n)
		}
	}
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
			if !exclus[n.ID] && n.SiteID == v.Courant.SiteID {
				v.Parents = append(v.Parents, n)
			}
		}
		resultats, err := resultatsRegle(ctx, d)
		if err != nil {
			erreur(w, r, err)
			return
		}
		v.Resultats = resultats == courant
		v.Deposer = peutDeposer(app.UtilisateurDe(ctx), v.Courant.SiteID)
		if v.Sensible, err = dossierSensible(ctx, d, courant); err != nil {
			erreur(w, r, err)
			return
		}
		if v.Fichiers, err = fichiersDuDossier(ctx, d, courant); err != nil {
			erreur(w, r, err)
			return
		}
		if v.Q = strings.TrimSpace(r.URL.Query().Get("q")); v.Q != "" {
			v.Fichiers = slices.DeleteFunc(v.Fichiers, func(f Fichier) bool {
				return !strings.Contains(strings.ToLower(f.Nom), strings.ToLower(v.Q))
			})
		}
		var memeArbre []Noeud // destinations d'un fichier : même arbre que le dossier
		for _, n := range liste {
			if n.SiteID == v.Courant.SiteID {
				memeArbre = append(memeArbre, n)
			}
		}
		if v.Sel, err = panneau(r, d, v, memeArbre); err != nil {
			erreur(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, gabarits, "bibliotheque", ui.Page{Code: code, Titre: i18n.TC(ctx, "library.title"), Nav: "bibliotheque", Donnees: v, Message: message})
}

// panneau rend le panneau du fichier ?sel= s'il est dans le dossier
// courant, nil sinon.
func panneau(r *http.Request, d *app.Deps, v vueBibliotheque, dossiers []Noeud) (*panneauFichier, error) {
	id, err := strconv.ParseInt(r.URL.Query().Get("sel"), 10, 64)
	if err != nil {
		return nil, nil
	}
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	for _, f := range v.Fichiers {
		if f.ID != id || v.Courant == nil {
			continue
		}
		complet, err := lireFichier(ctx, d, id)
		if err != nil {
			return nil, err
		}
		p := &panneauFichier{Fichier: *complet, Durees: durees, Dossiers: dossiers}
		p.Fermer, _ = ui.Avec(r.URL, "sel", "")
		if p.Sensible, err = dossierSensible(ctx, d, f.DossierID); err != nil {
			return nil, err
		}
		if p.Presences, err = transferts.Etat(ctx, d, id, u); err != nil {
			return nil, err
		}
		if p.Cibles, err = cibles(ctx, d, u); err != nil {
			return nil, err
		}
		return p, nil
	}
	return nil, nil
}

// versFichiersDuSite mène l'ancienne entrée d'un site dans la
// bibliothèque (/library?site=N) à l'onglet Fichiers du site, qui vérifie
// les droits ; rien n'est créé.
func versFichiersDuSite(w http.ResponseWriter, r *http.Request, v string) {
	site, ok := parametre(v)
	if !ok || site == nil {
		introuvable(w, r)
		return
	}
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(*site, 10)+"/files", http.StatusMovedPermanently)
}

// peutDeposer dit si u dépose dans un dossier du site site (0 =
// bibliothèque) : la bibliothèque demande bibliotheque.gerer, un dossier
// de site fichiers.site sur un site où u peut agir (auth.PeutAgir).
func peutDeposer(u *app.Utilisateur, site int64) bool {
	if site == 0 {
		return u.Peut(droits.BibliothequeGerer)
	}
	return auth.PeutAgir(u, &site) && u.Peut(droits.FichiersSite)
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
	if err := dossiersVisibles(r.Context(), d, app.UtilisateurDe(r.Context()), parent); err != nil {
		erreur(w, r, err)
		return
	}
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
	ctx := r.Context()
	if err := DossierVisible(ctx, d, app.UtilisateurDe(ctx), id); err != nil {
		erreur(w, r, err)
		return
	}
	sensible, err := dossierSensible(ctx, d, id)
	if err == nil {
		err = exigerElevationSi(ctx, sensible)
	}
	if eleverPuisRejouer(w, r, d, err, func(w http.ResponseWriter, r *http.Request) { renommer(w, r, d) }) {
		return
	}
	if err != nil {
		erreur(w, r, err)
		return
	}
	avant, apres, err := renommerDossier(ctx, d, id, r.PostFormValue("nom"))
	if err != nil {
		echecDossier(w, r, d, id, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.folder_renamed", avant+" → "+apres); err != nil {
		erreur(w, r, err)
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
	err := deplacerJournalise(r.Context(), d, id, parent)
	if eleverPuisRejouer(w, r, d, err, func(w http.ResponseWriter, r *http.Request) { deplacer(w, r, d) }) {
		return
	}
	if err != nil {
		echecDossier(w, r, d, id, err)
		return
	}
	versDossier(w, r, id)
}

// eleverPuisRejouer rejoue h sous auth.ExigerElevation quand err demande
// l'élévation (dossier sensible touché) et que la requête ne l'a pas déjà :
// sans jeton valide, la revalidation est demandée (403) ; avec, h est
// rejoué sous élévation. Dit si la requête a été servie.
func eleverPuisRejouer(w http.ResponseWriter, r *http.Request, d *app.Deps, err error, h http.HandlerFunc) bool {
	if !errors.Is(err, errElevation) || auth.Eleve(r.Context()) {
		return false
	}
	auth.ExigerElevation(d, h)(w, r)
	return true
}

// deplacerJournalise déplace le dossier id sous parent (nil = racine) et
// l'inscrit au journal ; l'un ou l'autre invisible pour l'utilisateur de
// ctx : errIntrouvable ; un dossier sensible touché : errElevation sans
// élévation ; un dossier qui sortirait des dossiers sensibles :
// errSortieSensible.
func deplacerJournalise(ctx context.Context, d *app.Deps, id int64, parent *int64) error {
	if err := dossiersVisibles(ctx, d, app.UtilisateurDe(ctx), &id, parent); err != nil {
		return err
	}
	if err := controlerDeplacementDossier(ctx, d, id, parent); err != nil {
		return err
	}
	nom, vers, err := deplacerDossier(ctx, d, id, parent)
	if err != nil {
		return err
	}
	u := app.UtilisateurDe(ctx)
	return journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.folder_moved", nom+" → "+vers)
}

// deplacerGlisse range un fichier ou un dossier glissé sur un dossier de
// l'arbre (vers vide = racine, pour un dossier seulement), puis revient
// au dossier d'où il a été glissé (retour), à défaut à la destination.
// Un nom déjà pris à la destination est refusé, jamais écrasé.
func deplacerGlisse(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	fichier, okF := parametre(r.PostFormValue("fichier"))
	dos, okD := parametre(r.PostFormValue("dossier"))
	vers, okV := parametre(r.PostFormValue("vers"))
	if !okF || !okD || !okV || (fichier == nil) == (dos == nil) {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(r.Context(), "library.error.form"))
		return
	}
	retour := dossierRetour(r.PostFormValue("retour"))
	if retour == 0 && vers != nil {
		retour = *vers
	}
	var err error
	switch {
	case dos != nil:
		err = deplacerJournalise(r.Context(), d, *dos, vers)
	case vers == nil: // un fichier est toujours dans un dossier
		err = errDeplacement
	default:
		err = deplacerFichierVisible(r.Context(), d, *fichier, *vers)
	}
	if eleverPuisRejouer(w, r, d, err, func(w http.ResponseWriter, r *http.Request) { deplacerGlisse(w, r, d) }) {
		return
	}
	if err != nil {
		echecDossier(w, r, d, retour, err)
		return
	}
	versDossier(w, r, retour)
}

// reglerResultatsIci fait du dossier de la bibliothèque le dossier des
// dépôts « bibliotheque » des scripts (réglage dossier_resultats).
func reglerResultatsIci(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := DossierVisible(ctx, d, app.UtilisateurDe(ctx), id); err != nil {
		erreur(w, r, err)
		return
	}
	site, _, err := portee(ctx, d, id)
	if err == nil && site != 0 {
		err = errResultatsSite
	}
	if err != nil {
		echecDossier(w, r, d, id, err)
		return
	}
	nom, err := nomDossier(ctx, d, id)
	if err == nil {
		err = reglerResultats(ctx, d, id)
	}
	if err != nil {
		erreur(w, r, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.results_folder", nom); err != nil {
		erreur(w, r, err)
		return
	}
	versDossier(w, r, id)
}

// supprimer supprime un dossier vide et revient à son parent.
func supprimer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := DossierVisible(ctx, d, app.UtilisateurDe(ctx), id); err != nil {
		erreur(w, r, err)
		return
	}
	sensible, err := dossierSensible(ctx, d, id)
	if err == nil {
		err = exigerElevationSi(ctx, sensible)
	}
	if eleverPuisRejouer(w, r, d, err, func(w http.ResponseWriter, r *http.Request) { supprimer(w, r, d) }) {
		return
	}
	if err != nil {
		erreur(w, r, err)
		return
	}
	nom, parent, err := supprimerDossier(ctx, d, id)
	if err != nil {
		echecDossier(w, r, d, id, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "library.audit.folder_deleted", nom); err != nil {
		erreur(w, r, err)
		return
	}
	versDossier(w, r, parent)
}

// envoyer lit le formulaire d'envoi partie par partie, sans jamais le
// mettre en mémoire ni sur disque en clair : les champs dossier et type
// précèdent les fichiers, chiffrés à mesure qu'ils arrivent. Sans type
// choisi, celui de chaque fichier est deviné.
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
	envoyes := 0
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
			if dossierID == 0 || DossierVisible(r.Context(), d, u, dossierID) != nil {
				introuvable(w, r)
				return
			}
			site, _, err := portee(r.Context(), d, dossierID)
			if err != nil {
				erreur(w, r, err)
				return
			}
			if !peutDeposer(u, site) {
				ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
				return
			}
			sensible, err := dossierSensible(r.Context(), d, dossierID)
			if err != nil {
				erreur(w, r, err)
				return
			}
			if sensible && !auth.Eleve(r.Context()) {
				auth.RefuserSansElevation(w, r, d)
				return
			}
			mf := m
			var contenu io.Reader = part
			if mf.Type == "" {
				var tete []byte
				tete, contenu = lireTete(part)
				mf.Type = detecterType(part.FileName(), tete)
			}
			fid, err := ajouter(r.Context(), d, dossierID, part.FileName(), contenu, u.ID, mf)
			if err != nil {
				echecDossier(w, r, d, dossierID, err)
				return
			}
			if sensible {
				nom := part.FileName()
				if f, err := lireFichier(r.Context(), d, fid); err == nil {
					nom = f.Nom
				}
				if err := journal.Ecrire(r.Context(), d.DB, &u.ID, u.Nom, nil, "library.audit.sensitive_added", nom); err != nil {
					erreur(w, r, err)
					return
				}
			}
			envoyes++
			continue
		}
		valeur, err := champ(part)
		if err != nil {
			echecDossier(w, r, d, dossierID, err)
			return
		}
		switch part.FormName() {
		case "elevation":
			// Jeton d'élévation d'un formulaire, livré avant les fichiers.
			if r, _, err = auth.ElevationDuChamp(r, d, valeur); err != nil {
				erreur(w, r, err)
				return
			}
		case "dossier":
			dossierID = dossierRetour(valeur)
		case "type":
			m.Type = valeur
		case "compatibilite":
			m.Compatibilite = valeur
		}
	}
	if envoyes == 0 {
		echecDossier(w, r, d, dossierID, errLecture{errors.New("aucun fichier")})
		return
	}
	versDossier(w, r, dossierID)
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
	u := app.UtilisateurDe(ctx)
	if err := FichierVisible(ctx, d, u, id); err != nil {
		erreur(w, r, err)
		return
	}
	f, err := lireFichier(ctx, d, id)
	if err != nil {
		erreur(w, r, err)
		return
	}
	liste, err := arbre(ctx, d, u, f.DossierID)
	if err != nil {
		erreur(w, r, err)
		return
	}
	v := vueFichier{Fichier: f, Fil: fil(liste, f.DossierID), Dossiers: liste, Types: choixTypes(), Durees: durees}
	if v.Sensible, err = dossierSensible(ctx, d, f.DossierID); err != nil {
		erreur(w, r, err)
		return
	}
	if v.Presences, err = transferts.Etat(ctx, d, id, u); err != nil {
		erreur(w, r, err)
		return
	}
	if v.Cibles, err = cibles(ctx, d, u); err != nil {
		erreur(w, r, err)
		return
	}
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
	if err := FichierVisible(r.Context(), d, app.UtilisateurDe(r.Context()), id); err != nil {
		erreur(w, r, err)
		return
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
	err := deplacerFichierVisible(r.Context(), d, id, *dossier)
	if eleverPuisRejouer(w, r, d, err, func(w http.ResponseWriter, r *http.Request) { deplacerFi(w, r, d) }) {
		return
	}
	if err != nil {
		echecFichier(w, r, d, id, err)
		return
	}
	http.Redirect(w, r, "/library/files/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// TypeAffichable rend le type MIME d'un fichier que le navigateur peut
// montrer sans risque (image matricielle ou PDF), d'après son extension ;
// "" sinon. Le SVG en est exclu : il porte du script.
func TypeAffichable(nom string) string {
	switch strings.ToLower(path.Ext(nom)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	}
	return ""
}

// telecharger rend le fichier déchiffré en flux ; ?view=1 le montre dans
// le navigateur s'il est affichable.
func telecharger(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := FichierVisible(ctx, d, app.UtilisateurDe(ctx), id); err != nil {
		erreur(w, r, err)
		return
	}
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
	sensible, err := dossierSensible(ctx, d, f.DossierID)
	if err != nil {
		erreur(w, r, err)
		return
	}
	action := "library.audit.downloaded"
	if sensible {
		action = "library.audit.sensitive_download"
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, f.Nom); err != nil {
		erreur(w, r, err)
		return
	}
	genre, disposition := "application/octet-stream", "attachment"
	if g := TypeAffichable(f.Nom); g != "" && r.URL.Query().Get("view") == "1" {
		genre, disposition = g, "inline"
	}
	w.Header().Set("Content-Type", genre)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Nom}))
	w.Header().Set("Content-Length", strconv.FormatInt(f.Taille, 10))
	if _, err := io.Copy(w, clair); err != nil {
		// Les en-têtes sont partis : la coupure suffit à signaler l'échec.
		log.Printf("bibliotheque: téléchargement de %d : %v", f.ID, err)
	}
}

// cibles rend les boîtiers visibles de u, non révoqués et en ligne.
func cibles(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]cible, error) {
	if d.Agents == nil {
		return nil, nil
	}
	filtre, args := auth.FiltreBoitiers(u, "")
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE revoque_le IS NULL AND `+filtre+` ORDER BY nom COLLATE NOCASE`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []cible
	for rows.Next() {
		var c cible
		if err := rows.Scan(&c.ID, &c.Nom); err != nil {
			return nil, err
		}
		if d.Agents.EnLigne(c.ID) {
			l = append(l, c)
		}
	}
	return l, rows.Err()
}

// envoyerVers prépare le fichier sur le boîtier choisi, pour l'une des
// durées proposées.
func envoyerVers(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idChemin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	boitier, ok := parametre(r.PostFormValue("boitier"))
	if !ok || boitier == nil {
		introuvable(w, r)
		return
	}
	if err := FichierVisible(ctx, d, app.UtilisateurDe(ctx), id); err != nil {
		erreur(w, r, err)
		return
	}
	heures, err := strconv.Atoi(r.PostFormValue("duree"))
	if err != nil || !slices.Contains(durees, heures) {
		afficherFichier(w, r, d, id, http.StatusBadRequest, i18n.TC(ctx, "library.send.error.duration"))
		return
	}
	// Un fichier sensible : élévation (siSensible), droit d'agir sur son
	// site, boîtier du même site et journal, contrôlés par Preparer.
	_, err = transferts.Preparer(ctx, d, app.UtilisateurDe(ctx), *boitier, id, time.Duration(heures)*time.Hour)
	switch {
	case errors.Is(err, transferts.ErrIntrouvable):
		introuvable(w, r)
	case errors.Is(err, transferts.ErrElevation), errors.Is(err, transferts.ErrSensible):
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
	case errors.Is(err, transferts.ErrHorsLigne):
		afficherFichier(w, r, d, id, http.StatusConflict, i18n.TC(ctx, "library.send.error.offline"))
	case err != nil:
		erreur(w, r, err)
	default:
		http.Redirect(w, r, "/library/files/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}
