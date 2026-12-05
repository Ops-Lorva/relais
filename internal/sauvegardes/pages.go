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

// joursSemaine sont les jours proposés pour le rythme « semaine », lundi
// d'abord (0 = dimanche, comme cron).
var joursSemaine = []int{1, 2, 3, 4, 5, 6, 0}

// longueurMinMotDePasse est la longueur minimale d'un mot de passe de
// scellement.
const longueurMinMotDePasse = 8

// Register monte la page Données des réglages (/settings/data), réservée
// aux admins ; ses actions gardent leur chemin /settings/storage/….
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /settings/storage", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/data", http.StatusMovedPermanently)
	}))
	mux.HandleFunc("GET /settings/data", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		afficher(w, r, d, http.StatusOK, "", false)
	}))
	mux.HandleFunc("POST /settings/storage", auth.Admin(func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) }))
	mux.HandleFunc("POST /settings/storage/backup", auth.Admin(func(w http.ResponseWriter, r *http.Request) { sauvegarderPage(w, r, d) }))
	mux.HandleFunc("GET /settings/data/next", auth.Admin(func(w http.ResponseWriter, r *http.Request) { prochainePage(w, r, d) }))
	// Une archive porte toute la base : la télécharger exige la revalidation.
	mux.HandleFunc("GET /settings/storage/archives/{nom}", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) })))
	mux.HandleFunc("POST /settings/storage/archives/{nom}", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) }))) // jeton dans le corps
	mux.HandleFunc("POST /settings/storage/archives/{nom}/sealed", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telechargerScellee(w, r, d) })))
}

// choix est une option d'une liste du formulaire.
type choix struct {
	Valeur, Libelle string
	Choisi          bool
}

// resultat est la dernière sauvegarde inscrite au journal.
type resultat struct {
	Quand  int64
	Ok     bool
	Detail string
}

type vuePage struct {
	Reglages
	Rythme         string // rythme affiché : ?r= sinon celui enregistré
	SourceCle      string // env | fichier
	Rythmes, Jours []choix
	Prochaine      string // « Prochaine : … », « Jamais »
	ProchaineKo    bool   // planification invalide
	AvecHeure      bool   // le rythme affiché se règle à l'heure
	Fuseau         string
	Dossier        string
	Libre          int64 // octets, -1 si inconnu
	Derniere       *resultat
	Archives       []Archive
	Ko             bool
	Saisie         bool   // saisie refusée réaffichée
	GarderSaisi    string // archives gardées, telles que saisies
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	afficherSaisie(w, r, d, code, message, ko, nil)
}

// afficherSaisie affiche la page ; saisie, si elle est donnée, remplace les
// réglages enregistrés dans le formulaire (saisie refusée, champ marqué).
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
	// ?r= montre les champs d'un autre rythme, sans rien enregistrer.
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

// placeLibre rend la place disponible dans dossier, -1 si inconnue.
func placeLibre(dossier string) int64 {
	var s unix.Statfs_t
	if err := unix.Statfs(dossier, &s); err != nil {
		return -1
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

// derniere lit au journal le résultat de la dernière sauvegarde.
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

// planifPostee lit rythme, heure, jour et cron (formulaire ou adresse).
func planifPostee(f url.Values) Planif {
	p := Planif{Rythme: f.Get("rythme"), Heure: f.Get("heure"), Cron: f.Get("cron")}
	p.Jour, _ = strconv.Atoi(f.Get("jour"))
	return p.nettoyer()
}

// apercu rend « Prochaine : lun. 07/12 à 02:30 » (échéance qui suit
// maintenant, dans loc), « Jamais », ou « Expression invalide ». Il ne
// reprend jamais la saisie.
func apercu(langue string, p Planif, maintenant time.Time, loc *time.Location) string {
	s, _ := apercuValide(langue, p, maintenant, loc)
	return s
}

// apercuValide est apercu, et dit si la planification est valide.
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

// prochainePage : GET /settings/data/next?rythme=&heure=&jour=&cron=,
// texte de l'aperçu (même calcul que le planificateur), en text/plain ;
// l'en-tête X-Relais-Planif vaut « invalide » pour une planification
// refusée.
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
		// Journalisé et notifié par Creer ; la page affiche le résultat.
		afficher(w, r, d, http.StatusInternalServerError, i18n.TC(ctx, "backup.error.failed"), true)
	default:
		http.Redirect(w, r, "/settings/data", http.StatusSeeOther)
	}
}

// archiveDemandee rend l'archive {nom} si c'est une archive listée ;
// sinon 404 rendu.
func archiveDemandee(w http.ResponseWriter, r *http.Request, d *app.Deps) (Archive, string, bool) {
	a, chemin, ok := Chemin(d.Cfg.Sauvegardes, r.PathValue("nom"))
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "backup.error.not_found"))
	}
	return a, chemin, ok
}

// entetesTelechargement pose les en-têtes d'une archive à télécharger.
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

// telechargerScellee scelle l'archive en flux vers la réponse : l'archive
// du volume n'est pas modifiée, le mot de passe n'est gardé nulle part.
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
	if len([]rune(mdp)) < longueurMinMotDePasse || mdp != r.PostForm.Get("confirmation") {
		afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.password"), true)
		return
	}
	nom := a.Nom[:len(a.Nom)-len(extension)] + "_aes" + extension
	ActeurDe(app.UtilisateurDe(ctx)).ecrire(ctx, d, "journal.backup_downloaded", a.Nom+" · AES-256")
	entetesTelechargement(w, nom)
	if err := Sceller(chemin, w, mdp); err != nil {
		// Les en-têtes sont partis : couper la connexion plutôt que de
		// laisser croire à une archive complète.
		log.Printf("sauvegardes: scellement de %s : %v", a.Nom, err)
		panic(http.ErrAbortHandler)
	}
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("sauvegardes: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
