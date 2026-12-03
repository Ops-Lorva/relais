package sources

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// intervalles sont les intervalles de synchronisation proposés.
var intervalles = []time.Duration{IntervalleMin, time.Hour, IntervalleDefaut, 24 * time.Hour}

// Register monte les pages des sources, réservées aux admins.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /settings/sources", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		afficher(w, r, d, http.StatusOK, "", Source{Type: "github", Ref: "main", Intervalle: IntervalleDefaut})
	}))
	mux.HandleFunc("POST /settings/sources", auth.Admin(func(w http.ResponseWriter, r *http.Request) { ajouterPage(w, r, d) }))
	mux.HandleFunc("POST /settings/sources/{id}/sync", auth.Admin(func(w http.ResponseWriter, r *http.Request) { synchroniserPage(w, r, d) }))
	mux.HandleFunc("POST /settings/sources/{id}/disable", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		activerPage(w, r, d, Desactiver)
	}))
	mux.HandleFunc("POST /settings/sources/{id}/enable", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		activerPage(w, r, d, Reactiver)
	}))
}

// ligne est une source dans la liste.
type ligne struct {
	Source
	Adresse           string // dépôt@branche, ou URL sans requête
	Scripts, Fichiers int
}

// choixIntervalle est une option de la liste des intervalles.
type choixIntervalle struct {
	Secondes int64
	Libelle  string
	Choisi   bool
}

type vuePage struct {
	Lignes      []ligne
	Saisie      Source
	Intervalles []choixIntervalle
	Ko          bool
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, saisie Source) {
	ctx := r.Context()
	sources, err := Lister(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	nombres, err := compterElements(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v := vuePage{Saisie: saisie, Ko: code != http.StatusOK}
	for _, s := range sources {
		l := ligne{Source: s, Scripts: nombres[s.ID]["script"], Fichiers: nombres[s.ID]["fichier"]}
		if s.Type == "github" {
			l.Adresse = s.Depot + "@" + s.Ref
		} else {
			l.Adresse = sansRequete(s.URL)
		}
		v.Lignes = append(v.Lignes, l)
	}
	for _, i := range intervalles {
		v.Intervalles = append(v.Intervalles, choixIntervalle{int64(i / time.Second), libelleIntervalle(r, i), i == saisie.Intervalle})
	}
	ui.Afficher(w, r, gabarits, "sources", ui.Page{Code: code, Titre: i18n.TC(ctx, "sources.title"), Nav: "reglages", Donnees: v, Message: message})
}

func libelleIntervalle(r *http.Request, i time.Duration) string {
	if i < time.Hour {
		return i18n.TN(i18n.LangueDe(r.Context()), "sources.interval.minutes", int(i/time.Minute), int(i/time.Minute))
	}
	return i18n.TN(i18n.LangueDe(r.Context()), "sources.interval.hours", int(i/time.Hour), int(i/time.Hour))
}

// compterElements rend, par source et par type, le nombre d'éléments présents.
func compterElements(r *http.Request, d *app.Deps) (map[int64]map[string]int, error) {
	rows, err := d.DB.QueryContext(r.Context(),
		`SELECT source_id, type, COUNT(*) FROM source_elements WHERE disparu_le IS NULL GROUP BY source_id, type`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[int64]map[string]int{}
	for rows.Next() {
		var id int64
		var typ string
		var n int
		if err := rows.Scan(&id, &typ, &n); err != nil {
			return nil, err
		}
		if m[id] == nil {
			m[id] = map[string]int{}
		}
		m[id][typ] = n
	}
	return m, rows.Err()
}

func ajouterPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "sources.error.form"))
		return
	}
	f := r.PostForm
	s := Source{Type: f.Get("type"), Nom: f.Get("nom"), Depot: f.Get("depot"), Ref: f.Get("ref"), URL: f.Get("url"), EnteteNom: f.Get("entete_nom")}
	if sec, err := strconv.ParseInt(f.Get("intervalle"), 10, 64); err == nil && sec > 0 {
		s.Intervalle = time.Duration(sec) * time.Second
	}
	secret := f.Get("jeton")
	if s.Type == "archive" {
		secret = f.Get("entete_valeur")
	}
	if _, err := Ajouter(ctx, d, app.UtilisateurDe(ctx), s, secret); err != nil {
		var saisie *ErrSaisie
		if errors.As(err, &saisie) {
			if s.Intervalle == 0 {
				s.Intervalle = IntervalleDefaut
			}
			afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, saisie.Cle), s)
			return
		}
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/sources", http.StatusSeeOther)
}

// sourceChemin lit la source {id} du chemin ; faux (et 404 rendu) si elle
// n'existe pas.
func sourceChemin(w http.ResponseWriter, r *http.Request, d *app.Deps) (Source, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil && id > 0 {
		s, _, err := lireSource(r.Context(), d, id)
		if err == nil {
			return s, true
		}
		if !errors.Is(err, ErrIntrouvable) {
			erreurInterne(w, r, err)
			return Source{}, false
		}
	}
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sources.error.not_found"))
	return Source{}, false
}

func synchroniserPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	s, ok := sourceChemin(w, r, d)
	if !ok {
		return
	}
	if err := ecrireJournal(ctx, d, app.UtilisateurDe(ctx), "journal.source_sync_requested", resume(s)); err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Un échec est noté dans la source, affichée par la liste.
	if err := Synchroniser(ctx, d, s.ID); errors.Is(err, ErrEnCours) {
		afficher(w, r, d, http.StatusConflict, i18n.TC(ctx, "sources.error.busy"), Source{Type: "github", Ref: "main", Intervalle: IntervalleDefaut})
		return
	}
	http.Redirect(w, r, "/settings/sources", http.StatusSeeOther)
}

func activerPage(w http.ResponseWriter, r *http.Request, d *app.Deps, f func(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error) {
	s, ok := sourceChemin(w, r, d)
	if !ok {
		return
	}
	if err := f(r.Context(), d, app.UtilisateurDe(r.Context()), s.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/sources", http.StatusSeeOther)
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("sources: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
