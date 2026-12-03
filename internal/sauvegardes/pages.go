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
	"os"
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// intervalles sont les intervalles proposés, en heures (0 = arrêt).
var intervalles = []int{0, 1, 6, 12, 24, 48, 168}

// longueurMinMotDePasse est la longueur minimale d'un mot de passe de
// scellement.
const longueurMinMotDePasse = 8

// Register monte l'onglet « Stockage » des réglages, réservé aux admins.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /settings/storage", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		afficher(w, r, d, http.StatusOK, "", false)
	}))
	mux.HandleFunc("POST /settings/storage", auth.Admin(func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) }))
	mux.HandleFunc("POST /settings/storage/backup", auth.Admin(func(w http.ResponseWriter, r *http.Request) { sauvegarderPage(w, r, d) }))
	// Une archive porte toute la base : la télécharger exige la revalidation.
	mux.HandleFunc("GET /settings/storage/archives/{nom}", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telecharger(w, r, d) })))
	mux.HandleFunc("POST /settings/storage/archives/{nom}/sealed", auth.Admin(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { telechargerScellee(w, r, d) })))
}

type choixIntervalle struct {
	Heures  int
	Libelle string
	Choisi  bool
}

// resultat est la dernière sauvegarde inscrite au journal.
type resultat struct {
	Quand  int64
	Ok     bool
	Detail string
}

type vuePage struct {
	Reglages
	Intervalles []choixIntervalle
	Dossier     string
	Libre       int64 // octets, -1 si inconnu
	Derniere    *resultat
	Archives    []Archive
	Ko          bool
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	ctx := r.Context()
	reg, err := LireReglages(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	archives, err := Lister(d.Cfg.Sauvegardes)
	if err != nil {
		log.Printf("sauvegardes: liste : %v", err)
	}
	v := vuePage{Reglages: reg, Dossier: d.Cfg.Sauvegardes, Libre: placeLibre(d.Cfg.Sauvegardes), Archives: archives, Ko: ko}
	langue := i18n.LangueDe(ctx)
	for _, h := range intervalles {
		libelle := i18n.T(langue, "backup.interval.off")
		if h > 0 {
			libelle = i18n.TN(langue, "backup.interval.hours", h, h)
		}
		v.Intervalles = append(v.Intervalles, choixIntervalle{h, libelle, h == reg.IntervalleH})
	}
	if v.Derniere, err = derniere(ctx, d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "stockage", ui.Page{Code: code, Titre: i18n.TC(ctx, "backup.title"), Nav: "reglages", Donnees: v, Message: message})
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
	intervalle, err1 := strconv.Atoi(r.PostForm.Get("intervalle"))
	garder, err2 := strconv.Atoi(r.PostForm.Get("garder"))
	if err1 != nil || err2 != nil {
		afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.settings"), true)
		return
	}
	err := EcrireReglages(ctx, d, app.UtilisateurDe(ctx), Reglages{IntervalleH: intervalle, Garder: garder})
	if errors.Is(err, ErrReglages) {
		afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "backup.error.settings"), true)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/storage", http.StatusSeeOther)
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
		http.Redirect(w, r, "/settings/storage", http.StatusSeeOther)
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
