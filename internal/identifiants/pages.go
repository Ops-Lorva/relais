package identifiants

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// site est le site de l'adresse /sites/{id}/credentials.
type site struct {
	ID  int64
	Nom string
}

// Chemin rend l'adresse de la liste des identifiants du site.
func (s site) Chemin() string { return "/sites/" + strconv.FormatInt(s.ID, 10) + "/credentials" }

// formulaireDonnees est la donnée du gabarit formulaire : ID nul pour un
// nouvel identifiant. Aucune valeur secrète n'y figure, seulement Definis.
type formulaireDonnees struct {
	Identifiant
	Site   site
	Champs []string // colonnes, dans l'ordre
	Tete   fiche.TeteSite
	// Reveler : POST qui rend les valeurs à poser dans les champs, vide
	// sans le droit de voir les mots de passe ; Historique : anciennes
	// valeurs.
	Reveler    string
	Historique vueHistorique
}

// tete lit l'en-tête de la fiche du site s, onglet Identifiants.
func tete(r *http.Request, d *app.Deps, s site) (fiche.TeteSite, error) {
	t, err := fiche.Site(r.Context(), d, app.UtilisateurDe(r.Context()), s.ID)
	t.Onglet = "credentials"
	return t, err
}

// lireSite rend le site de l'URL s'il existe et que l'utilisateur le voit ;
// 404 sinon, sans dire lequel des deux.
func lireSite(w http.ResponseWriter, r *http.Request, d *app.Deps) (site, bool) {
	var s site
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		err = d.DB.QueryRowContext(r.Context(), `SELECT id, nom FROM sites WHERE id = ?`, id).Scan(&s.ID, &s.Nom)
	}
	switch {
	case err == nil && auth.PeutVoirSite(app.UtilisateurDe(r.Context()), &s.ID):
		return s, true
	case err == nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, strconv.ErrRange):
		introuvable(w, r)
	default:
		erreurInterne(w, r, err)
	}
	return s, false
}

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	u := app.UtilisateurDe(r.Context())
	l, err := lister(r.Context(), d, u, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var aRanger []Identifiant
	if u.Peut(droits.IdentifiantsGerer) {
		if aRanger, err = ARanger(r.Context(), d); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	t, err := tete(r, d, s)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: s.Nom, Nav: "sites",
		Donnees: struct {
			Tete    fiche.TeteSite
			Site    site
			Liste   []Identifiant
			Champs  []string
			ARanger []Identifiant
		}{t, s, l, colonnes(), aRanger}})
}

func colonnes() []string {
	c := make([]string, len(champs))
	for k, ch := range champs {
		c[k] = ch.Colonne
	}
	return c
}

// afficherFormulaire rend le formulaire (code 400 et message sur erreur).
func afficherFormulaire(w http.ResponseWriter, r *http.Request, d *app.Deps, f formulaireDonnees, erreur error) {
	f.Champs = colonnes()
	var err error
	if f.Tete, err = tete(r, d, f.Site); err != nil {
		erreurInterne(w, r, err)
		return
	}
	titre := i18n.TC(r.Context(), "credentials.new.title")
	if f.ID != 0 {
		titre = f.Nom
		if f.Historique.Anciennes, err = anciennes(r.Context(), d, f.ID); err != nil {
			erreurInterne(w, r, err)
			return
		}
		if app.UtilisateurDe(r.Context()).Peut(droits.IdentifiantsVoir) {
			base := f.Site.Chemin() + "/" + strconv.FormatInt(f.ID, 10)
			f.Reveler, f.Historique.Adresse = base+"/reveal", base+"/history/reveal"
		}
	}
	p := ui.Page{Titre: titre, Nav: "sites", Donnees: f}
	if erreur != nil {
		p.Code = http.StatusBadRequest
		p.Message = i18n.TC(r.Context(), "credentials.error.name_required")
	}
	ui.Afficher(w, r, gabarits, "formulaire", p)
}

// lireValeurs lit les valeurs postées et les champs à effacer. Les
// valeurs ne repartent jamais vers un gabarit ; portée et cible postées
// sont ignorées : elles viennent de l'adresse. Avec « revele » (valeurs
// posées dans les champs par « Voir »), un champ vidé est effacé.
func lireValeurs(r *http.Request) (map[string]string, []string) {
	v := map[string]string{}
	var effacer []string
	revele := r.PostFormValue("revele") != ""
	for _, c := range champs {
		v[c.Cle] = r.PostFormValue(c.Colonne)
		if c.Colonne != "cle_ssh" {
			v[c.Cle] = strings.TrimSpace(v[c.Cle])
		}
		if r.PostFormValue("effacer_"+c.Colonne) != "" || revele && v[c.Cle] == "" {
			effacer = append(effacer, c.Cle)
		}
	}
	return v, effacer
}

func pageNouveau(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if s, ok := lireSite(w, r, d); ok {
		afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: Identifiant{Portee: PorteeSite, SiteID: s.ID}, Site: s}, nil)
	}
}

func creerPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	i := Identifiant{Nom: r.PostFormValue("nom"), Portee: PorteeSite, SiteID: s.ID}
	v, _ := lireValeurs(r)
	_, err := creer(r.Context(), d, app.UtilisateurDe(r.Context()), i, v)
	if errors.Is(err, ErrNomVide) {
		afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: i, Site: s}, err)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, s.Chemin(), http.StatusSeeOther)
}

// lireID rend le site et l'identifiant de l'URL, non retiré, non archivé,
// rattaché à ce site (le sien, ou celui de son boîtier) ; 404 sinon.
func lireID(w http.ResponseWriter, r *http.Request, d *app.Deps) (site, Identifiant, bool) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return s, Identifiant{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil {
		err = ErrIntrouvable
	} else {
		var i Identifiant
		if i, err = lire(r.Context(), d, id); err == nil {
			if i.site != nil && *i.site == s.ID {
				return s, i, true
			}
			err = ErrIntrouvable
		}
	}
	if errors.Is(err, ErrIntrouvable) {
		introuvable(w, r)
	} else {
		erreurInterne(w, r, err)
	}
	return s, Identifiant{}, false
}

func pageModifier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if s, i, ok := lireID(w, r, d); ok {
		afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: i, Site: s}, nil)
	}
}

func enregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ancien, ok := lireID(w, r, d)
	if !ok {
		return
	}
	// Seuls le nom et les valeurs changent ; portée et cible restent.
	i := ancien
	i.Nom = r.PostFormValue("nom")
	v, effacer := lireValeurs(r)
	err := modifier(r.Context(), d, app.UtilisateurDe(r.Context()), ancien.ID, i, v, effacer)
	if errors.Is(err, ErrNomVide) {
		afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: i, Site: s}, err)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, s.Chemin(), http.StatusSeeOther)
}

func retirerPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, i, ok := lireID(w, r, d)
	if !ok {
		return
	}
	if err := retirer(r.Context(), d, app.UtilisateurDe(r.Context()), i.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, s.Chemin(), http.StatusSeeOther)
}

// versSites : GET /credentials et /credentials/new, fermées depuis la
// 0.7 : 301 vers la liste des sites, aucune liste servie.
func versSites(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/sites", http.StatusMovedPermanently)
}

// ancienneFiche : GET /credentials/{id}/edit → 301 vers la fiche dans son
// site (site de l'identifiant ou de son boîtier) ; pour un ancien global,
// sa première copie dans un site que l'utilisateur voit ; sinon /sites.
// Rien n'est révélé d'un site que l'utilisateur ne voit pas.
func ancienneFiche(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	u := app.UtilisateurDe(r.Context())
	cible := "/sites"
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		rows, err := d.DB.QueryContext(r.Context(), `SELECT i.id, CASE WHEN i.portee = 'site' THEN i.site_id ELSE b.site_id END
			FROM identifiants i LEFT JOIN boitiers b ON b.id = i.boitier_id
			WHERE i.retire_le IS NULL AND i.archive_le IS NULL AND i.portee != 'global' AND (i.id = ? OR i.copie_de = ?)
			ORDER BY i.id = ? DESC, i.id`, id, id, id)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var cid int64
			var s sql.NullInt64
			if err := rows.Scan(&cid, &s); err != nil {
				erreurInterne(w, r, err)
				return
			}
			if s.Valid && auth.PeutVoirSite(u, &s.Int64) {
				cible = "/sites/" + strconv.FormatInt(s.Int64, 10) + "/credentials/" + strconv.FormatInt(cid, 10)
				break
			}
		}
		if err := rows.Err(); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	http.Redirect(w, r, cible, http.StatusMovedPermanently)
}

// introuvable répond 404 (page inconnue, ou ancienne adresse d'écriture
// de /credentials).
func introuvable(w http.ResponseWriter, r *http.Request) {
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "credentials.error.not_found"))
}

// erreurInterne journalise err (jamais une valeur : les erreurs du coffre
// n'en portent pas) et rend une page 500.
func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("identifiants: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
