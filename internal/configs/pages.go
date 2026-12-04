package configs

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"slices"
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

// contexte : lignes inchangées autour d'un change.
const contexte = 3

// limiteListe : versions montrées par liste.
const limiteListe = 200

// monter : /configs (à classer, dernières versions), historique d'un
// équipement (/configs?equipment=<id>), version masquée, téléchargement masqué, comparaison ; en
// clair (page ou fichier) sous élévation, journalisé.
func monter(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	mux.HandleFunc("GET /configs", avec(liste))
	mux.HandleFunc("GET /configs/compare", avec(comparer))
	mux.HandleFunc("GET /configs/{id}", avec(voir))
	mux.HandleFunc("GET /configs/{id}/download", avec(telecharger))
	mux.HandleFunc("GET /configs/{id}/secrets", auth.ExigerElevation(d, avec(secrets)))
	mux.HandleFunc("GET /configs/{id}/download/clear", auth.ExigerElevation(d, avec(telechargerClair)))
	mux.HandleFunc("POST /configs/{id}/classify", avec(classer))
}

// pageListe est la donnée de liste.html (/configs et historique).
type pageListe struct {
	Equipement *Choix // historique d'un équipement ; nil : toutes
	AClasser   []Version
	Versions   []Version
}

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if r.URL.Query().Has("equipment") {
		historique(w, r, d)
		return
	}
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	var p pageListe
	var err error
	if p.AClasser, err = versions(ctx, d, u, `c.a_classer = 1`, limiteListe); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if p.Versions, err = versions(ctx, d, u, `c.a_classer = 0`, limiteListe); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "configs.title"), Nav: "configs", Donnees: p})
}

func historique(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id, _ := strconv.ParseInt(r.URL.Query().Get("equipment"), 10, 64)
	var e Choix
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT id, IFNULL(nom, ''), serie, site_id FROM equipements WHERE id = ?`, id).Scan(&e.ID, &e.Nom, &e.Serie, &site)
	if errors.Is(err, sql.ErrNoRows) {
		introuvable(w, r)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	l, err := versions(ctx, d, u, `c.equipement_id = ?`, limiteListe, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var s *int64
	if site.Valid {
		s = &site.Int64
	}
	if len(l) == 0 && !auth.PeutVoirSite(u, s) {
		introuvable(w, r)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "configs.history.title", e.Nom), Nav: "configs",
		Donnees: pageListe{Equipement: &e, Versions: l}})
}

// pageVersion est la donnée de version.html.
type pageVersion struct {
	Version
	Lignes     []string
	Clair      bool // secrets affichés (sous élévation)
	Secrets    bool // l'utilisateur peut les afficher
	Precedente int64
	Classer    bool    // à classer, et l'utilisateur peut la classer
	Choix      []Choix // équipements proposés
}

// version lit la version visible de la requête ; sinon a déjà répondu.
func version(w http.ResponseWriter, r *http.Request, d *app.Deps) (Version, bool) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	v, err := versionVisible(r.Context(), d, app.UtilisateurDe(r.Context()), id)
	if errors.Is(err, errIntrouvable) {
		introuvable(w, r)
		return v, false
	}
	if err != nil {
		erreurInterne(w, r, err)
		return v, false
	}
	return v, true
}

func voir(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficher(w, r, d, false)
}

func secrets(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficher(w, r, d, true)
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, clair bool) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v, ok := version(w, r, d)
	if !ok {
		return
	}
	if clair && !peutAfficherSecrets(u, v) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	contenu, err := lire(d, v.chemin)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	texte := string(contenu)
	if clair {
		if err := journaliserSecrets(ctx, d, u, v, "configs.audit.secrets_shown"); err != nil {
			erreurInterne(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
	} else {
		texte = Masquer(texte)
	}
	p := pageVersion{Version: v, Lignes: decouper(texte), Clair: clair, Secrets: peutAfficherSecrets(u, v)}
	if v.EquipementID != 0 {
		err = d.DB.QueryRowContext(ctx, `SELECT id FROM configs WHERE equipement_id = ? AND type = ? AND (recue_le < ? OR (recue_le = ? AND id < ?))
			ORDER BY recue_le DESC, id DESC LIMIT 1`, v.EquipementID, v.Type, v.RecueLe, v.RecueLe, v.ID).Scan(&p.Precedente)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			erreurInterne(w, r, err)
			return
		}
	} else if p.Classer = v.AClasser && peutModifier(u, v); p.Classer {
		if p.Choix, err = equipementsPour(ctx, d, v); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, gabarits, "version", ui.Page{Titre: titreVersion(ctx, v), Nav: "configs", Donnees: p})
}

func titreVersion(ctx context.Context, v Version) string {
	if v.EquipementID == 0 {
		return i18n.TC(ctx, "configs.version.unclassified", v.Nom)
	}
	return i18n.TC(ctx, "configs.version.title", v.Equipement)
}

// journaliserSecrets note un affichage en clair : équipement (nom et
// série, ou nom du fichier à classer) et version, jamais le contenu.
func journaliserSecrets(ctx context.Context, d *app.Deps, u *app.Utilisateur, v Version, action string) error {
	quoi := v.Nom
	if v.EquipementID != 0 {
		quoi = v.Equipement + " " + v.Serie
	}
	boitier := &v.BoitierID
	if v.BoitierID == 0 {
		boitier = nil
	}
	return journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, boitier, action, fmt.Sprintf("%s version %d (%s)", quoi, v.ID, v.Type))
}

// ErrInterdit : ni admin ni technicien du site de la configuration.
var ErrInterdit = errors.New("configs: configuration en clair réservée à l'admin et aux techniciens du site")

// ClairDepot applique au dépôt running ou startup d'une exécution,
// téléchargé déchiffré depuis son suivi (executions), le droit et le
// journal de « Télécharger en clair » : admin, ou technicien du site de
// l'exécution (celui de la configuration qu'elle a déposée ; une
// exécution sans site, admin seulement), sinon ErrInterdit ; puis
// configs.audit.secrets_downloaded. Le journal nomme la version que le
// dépôt a créée, à défaut celle du boîtier de même type et de même
// contenu (dépôt identique au précédent), à défaut le dépôt lui-même.
// L'élévation reste à l'appelant.
func ClairDepot(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, siteID *int64, execID, nom, typ, sha string) error {
	if !peutAfficherSecrets(u, Version{SiteID: siteID}) {
		return ErrInterdit
	}
	v, err := scannerVersion(d.DB.QueryRowContext(ctx, requeteVersions+` WHERE c.boitier_id = ? AND c.type = ?
		AND ((c.execution_id = ? AND c.nom = ?) OR c.sha256 = ?)
		ORDER BY (c.execution_id = ? AND c.nom = ?) DESC, c.id DESC LIMIT 1`, boitierID, typ, execID, nom, sha, execID, nom))
	if errors.Is(err, sql.ErrNoRows) {
		v, err = Version{Nom: execID + " " + nom, BoitierID: boitierID, Type: typ}, nil
	}
	if err != nil {
		return err
	}
	return journaliserSecrets(ctx, d, u, v, "configs.audit.secrets_downloaded")
}

func telecharger(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	envoyerFichier(w, r, d, false)
}

func telechargerClair(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	envoyerFichier(w, r, d, true)
}

// envoyerFichier rend la version en pièce jointe : masquée, ou en clair
// (élévation déjà vérifiée, droit et journal ici).
func envoyerFichier(w http.ResponseWriter, r *http.Request, d *app.Deps, clair bool) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v, ok := version(w, r, d)
	if !ok {
		return
	}
	if clair && !peutAfficherSecrets(u, v) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	contenu, err := lire(d, v.chemin)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	nom := nomFichier(v)
	if clair {
		if err := journaliserSecrets(ctx, d, u, v, "configs.audit.secrets_downloaded"); err != nil {
			erreurInterne(w, r, err)
			return
		}
	} else {
		contenu = []byte(Masquer(string(contenu)))
		nom = strings.TrimSuffix(nom, ".txt") + "-" + i18n.TC(ctx, "configs.file.masked") + ".txt"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": nom}))
	w.Header().Set("Content-Length", strconv.Itoa(len(contenu)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := w.Write(contenu); err != nil {
		log.Printf("configs: envoi de la version %d : %v", v.ID, err)
	}
}

// nomFichier : <équipement ou fichier>-<type>-<id>.txt
func nomFichier(v Version) string {
	base := v.Equipement
	if base == "" {
		base = v.Nom
	}
	base = strings.Map(func(c rune) rune {
		if c == '/' || c == '\\' || c < 0x20 || c == 0x7f {
			return '_'
		}
		return c
	}, base)
	return fmt.Sprintf("%s-%s-%d.txt", base, v.Type, v.ID)
}

// pageComparaison est la donnée de comparaison.html.
type pageComparaison struct {
	A, B  Version
	Blocs []Bloc
}

// comparer sert GET /configs/compare?a=&b= : deux versions visibles,
// masquées avant la comparaison.
func comparer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	var vs [2]Version
	var textes [2][]string
	for i, cle := range []string{"a", "b"} {
		id, _ := strconv.ParseInt(r.URL.Query().Get(cle), 10, 64)
		v, err := versionVisible(ctx, d, u, id)
		if errors.Is(err, errIntrouvable) {
			introuvable(w, r)
			return
		}
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		contenu, err := lire(d, v.chemin)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		vs[i], textes[i] = v, decouper(Masquer(string(contenu)))
	}
	ui.Afficher(w, r, gabarits, "comparaison", ui.Page{Titre: i18n.TC(ctx, "configs.compare.title"), Nav: "configs",
		Donnees: pageComparaison{A: vs[0], B: vs[1], Blocs: Blocs(Comparer(textes[0], textes[1]), contexte)}})
}

// classer sert POST /configs/{id}/classify : rattache une version « à
// classer » à un équipement de son site (equipementsPour). Réservé aux
// admins et aux techniciens du site (peutModifier), journalisé.
func classer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v, ok := version(w, r, d)
	if !ok {
		return
	}
	if !peutModifier(u, v) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	if !v.AClasser {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "configs.error.classified"))
		return
	}
	eq, _ := strconv.ParseInt(r.PostFormValue("equipement"), 10, 64)
	choix, err := equipementsPour(ctx, d, v)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	i := slices.IndexFunc(choix, func(c Choix) bool { return c.ID == eq })
	if i < 0 {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "configs.error.equipment"))
		return
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE configs SET equipement_id = ?, serie = ?, a_classer = 0 WHERE id = ? AND a_classer = 1`, eq, choix[i].Serie, v.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "configs.error.classified"))
		return
	}
	boitier := &v.BoitierID
	if v.BoitierID == 0 {
		boitier = nil
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, boitier, "configs.audit.classified",
		fmt.Sprintf("version %d %s → %s %s", v.ID, v.Nom, choix[i].Nom, choix[i].Serie)); err != nil {
		log.Printf("configs: journal : %v", err)
	}
	http.Redirect(w, r, "/configs/"+strconv.FormatInt(v.ID, 10), http.StatusSeeOther)
}

func introuvable(w http.ResponseWriter, r *http.Request) {
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "configs.error.not_found"))
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("configs: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
