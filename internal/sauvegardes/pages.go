package sauvegardes

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// joursSemaine are the days offered for the "semaine" rhythm, Monday
// first (0 = Sunday, as in cron).
var joursSemaine = []int{1, 2, 3, 4, 5, 6, 0}

// Register mounts the settings' Données page (/settings/data), reserved
// for admins; its actions keep their /settings/storage/… path.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /settings/storage", gerer(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/data", http.StatusMovedPermanently)
	}))
	mux.HandleFunc("GET /settings/data", gerer(func(w http.ResponseWriter, r *http.Request) {
		afficher(w, r, d, http.StatusOK, "", false)
	}))
	// The retention decides how many archives survive: changing the
	// settings requires revalidation.
	mux.HandleFunc("POST /settings/storage", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) })))
	mux.HandleFunc("POST /settings/storage/backup", gerer(func(w http.ResponseWriter, r *http.Request) { sauvegarderPage(w, r, d) }))
	mux.HandleFunc("GET /settings/data/next", gerer(func(w http.ResponseWriter, r *http.Request) { prochainePage(w, r, d) }))
	// An archive carries the whole database: downloading it requires
	// revalidation.
	mux.HandleFunc("GET /settings/storage/archives/{nom}", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) })))
	mux.HandleFunc("POST /settings/storage/archives/{nom}", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) }))) // token in the body
	mux.HandleFunc("POST /settings/storage/archives/{nom}/sealed", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telechargerScellee(w, r, d) })))
}

// choix is an option of a form list.
type choix struct {
	Valeur, Libelle string
	Choisi          bool
}

// resultat is the last backup recorded in the log.
type resultat struct {
	Quand  int64
	Ok     bool
	Detail string
}

type vuePage struct {
	Reglages
	Rythme         string // displayed rhythm: ?r= otherwise the recorded one
	SourceCle      string // env | fichier
	Rythmes, Jours []choix
	Prochaine      string // "Prochaine : …", "Jamais"
	ProchaineKo    bool   // invalid schedule
	AvecHeure      bool   // the displayed rhythm is set by the hour
	Fuseau         string
	Dossier        string
	Libre          int64 // bytes, -1 if unknown
	Derniere       *resultat
	Archives       []Archive
	Ko             bool
	Saisie         bool   // refused input redisplayed
	GarderSaisi    string // kept archives, as entered
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	afficherSaisie(w, r, d, code, message, ko, nil)
}

// afficherSaisie displays the page; saisie, if given, replaces the
// recorded settings in the form (refused input, field marked).
func afficherSaisie(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool, saisie *Reglages) {
	ctx := r.Context()
	reg, err := LireReglages(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if saisie != nil {
		reg = *saisie
	}
	archives, err := Lister(d.Cfg.Sauvegardes)
	if err != nil {
		log.Printf("sauvegardes: liste : %v", err)
	}
	v := vuePage{Reglages: reg, Rythme: reg.Planif.Rythme, SourceCle: d.Cfg.SourceCle, Dossier: d.Cfg.Sauvegardes,
		Libre: placeLibre(d.Cfg.Sauvegardes), Archives: archives, Ko: ko}
	// ?r= shows the fields of another rhythm, without recording anything.
	if q := r.URL.Query().Get("r"); slices.Contains(Rythmes, q) {
		v.Rythme = q
	}
	langue := i18n.LangueDe(ctx)
	for _, x := range Rythmes {
		v.Rythmes = append(v.Rythmes, choix{x, i18n.T(langue, "backup.rythme."+x), x == v.Rythme})
	}
	for _, j := range joursSemaine {
		v.Jours = append(v.Jours, choix{strconv.Itoa(j), i18n.T(langue, "backup.day."+strconv.Itoa(j)),
			reg.Planif.Rythme == RythmeSemaine && j == reg.Planif.Jour})
	}
	loc := reglages.Fuseau(ctx, d)
	v.Fuseau = loc.String()
	p := reg.Planif
	p.Rythme = v.Rythme
	if p.Heure == "" {
		p.Heure = PlanifDefaut.Heure
	}
	var ok bool
	v.Prochaine, ok = apercuValide(langue, p, time.Now(), loc)
	v.ProchaineKo = !ok
	if v.Saisie = saisie != nil; v.Saisie {
		v.GarderSaisi = r.PostForm.Get("garder")
	}
	v.AvecHeure = slices.Contains([]string{Rythme6h, Rythme12h, RythmeJour, RythmeSemaine}, v.Rythme)
	if v.Derniere, err = derniere(ctx, d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "stockage", ui.Page{Code: code, Titre: i18n.TC(ctx, "ui.settings.data"), Nav: "reglages", Donnees: v, Message: message})
}

// placeLibre returns the space available in dossier, -1 if unknown.
func placeLibre(dossier string) int64 {
	var s unix.Statfs_t
	if err := unix.Statfs(dossier, &s); err != nil {
		return -1
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

// derniere reads in the log the result of the last backup.
func derniere(ctx context.Context, d *app.Deps) (*resultat, error) {
	var res resultat
	var action string
	err := d.DB.QueryRowContext(ctx, `SELECT quand, action, detail FROM journal
		WHERE action IN ('journal.backup_created', 'journal.backup_failed') ORDER BY id DESC LIMIT 1`).Scan(&res.Quand, &action, &res.Detail)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	res.Ok = action == "journal.backup_created"
	return &res, nil
}

func modifier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.settings"), true)
		return
	}
	saisie := Reglages{Planif: planifPostee(r.Form)}
	garder, err := strconv.Atoi(r.PostForm.Get("garder"))
	if err != nil {
		saisie.Garder = -1
		afficherSaisie(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.settings"), true, &saisie)
		return
	}
	saisie.Garder = garder
	err = EcrireReglages(ctx, d, app.UtilisateurDe(ctx), saisie)
	if errors.Is(err, ErrReglages) {
		afficherSaisie(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.settings"), true, &saisie)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/data", http.StatusSeeOther)
}

// planifPostee reads rythme, heure, jour and cron (form or address).
func planifPostee(f url.Values) Planif {
	p := Planif{Rythme: f.Get("rythme"), Heure: f.Get("heure"), Cron: f.Get("cron")}
	p.Jour, _ = strconv.Atoi(f.Get("jour"))
	return p.nettoyer()
}

// apercu returns "Prochaine : lun. 07/12 à 02:30" (deadline following
// now, in loc), "Jamais", or "Expression invalide". It never echoes the
// input.
func apercu(langue string, p Planif, maintenant time.Time, loc *time.Location) string {
	s, _ := apercuValide(langue, p, maintenant, loc)
	return s
}

// apercuValide is apercu, and says whether the schedule is valid.
func apercuValide(langue string, p Planif, maintenant time.Time, loc *time.Location) (string, bool) {
	p = p.nettoyer()
	if p.Rythme == RythmeJamais {
		return i18n.T(langue, "backup.rythme.jamais"), true
	}
	if p.Valider() != nil {
		return i18n.T(langue, "backup.invalid"), false
	}
	t, ok := p.Prochaine(maintenant, loc)
	if !ok {
		return i18n.T(langue, "backup.invalid"), false
	}
	t = t.In(loc)
	return i18n.T(langue, "backup.next", i18n.T(langue, "backup.day.short."+strconv.Itoa(int(t.Weekday()))), t.Format("02/01"), t.Format("15:04")), true
}

// prochainePage: GET /settings/data/next?rythme=&heure=&jour=&cron=, text
// of the preview (same computation as the scheduler), in text/plain; the
// X-Relais-Planif header is "invalide" for a refused schedule.
func prochainePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	s, ok := apercuValide(i18n.LangueDe(ctx), planifPostee(r.URL.Query()), time.Now(), reglages.Fuseau(ctx, d))
	if !ok {
		w.Header().Set("X-Relais-Planif", "invalide")
	}
	io.WriteString(w, s)
}

func sauvegarderPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	_, err := Creer(ctx, d, ActeurDe(app.UtilisateurDe(ctx)))
	switch {
	case errors.Is(err, ErrEnCours):
		afficher(w, r, d, http.StatusConflict, i18n.TC(ctx, "backup.error.busy"), true)
	case err != nil:
		// Logged and notified by Creer; the page displays the result.
		afficher(w, r, d, http.StatusInternalServerError, i18n.TC(ctx, "backup.error.failed"), true)
	default:
		http.Redirect(w, r, "/settings/data", http.StatusSeeOther)
	}
}

// archiveDemandee returns archive {nom} if it is a listed archive;
// otherwise 404 rendered.
func archiveDemandee(w http.ResponseWriter, r *http.Request, d *app.Deps) (Archive, string, bool) {
	a, chemin, ok := Chemin(d.Cfg.Sauvegardes, r.PathValue("nom"))
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "backup.error.not_found"))
	}
	return a, chemin, ok
}

// entetesTelechargement sets the headers of an archive to download.
func entetesTelechargement(w http.ResponseWriter, nom string) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": nom}))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func telecharger(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	a, chemin, ok := archiveDemandee(w, r, d)
	if !ok {
		return
	}
	f, err := os.Open(chemin)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer f.Close()
	ActeurDe(app.UtilisateurDe(r.Context())).ecrire(r.Context(), d, "journal.backup_downloaded", a.Nom)
	entetesTelechargement(w, a.Nom)
	w.Header().Set("Content-Length", strconv.FormatInt(a.Taille, 10))
	if _, err := io.Copy(w, f); err != nil {
		log.Printf("sauvegardes: téléchargement de %s : %v", a.Nom, err)
	}
}

// telechargerScellee seals the archive as a stream into the response: the
// volume's archive is not modified, the password is kept nowhere.
func telechargerScellee(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	a, chemin, ok := archiveDemandee(w, r, d)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.password"), true)
		return
	}
	mdp := r.PostForm.Get("mot_de_passe")
	if utf8.RuneCountInString(mdp) < LongueurMinPhrase || mdp != r.PostForm.Get("confirmation") {
		afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.password"), true)
		return
	}
	nom := a.Nom[:len(a.Nom)-len(extension)] + "_aes" + extension
	ActeurDe(app.UtilisateurDe(ctx)).ecrire(ctx, d, "journal.backup_downloaded", a.Nom+" · AES-256")
	entetesTelechargement(w, nom)
	if err := Sceller(chemin, w, mdp); err != nil {
		// The headers are gone: cut the connection rather than letting it look
		// like a complete archive.
		log.Printf("sauvegardes: scellement de %s : %v", a.Nom, err)
		panic(http.ErrAbortHandler)
	}
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("sauvegardes: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
