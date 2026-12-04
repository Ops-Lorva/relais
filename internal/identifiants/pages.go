package identifiants

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// cible est un choix des listes de cibles (site, boîtier, port).
type cible struct {
	Valeur, Libelle string
}

// formulaireDonnees est la donnée du gabarit formulaire : ID nul pour un
// nouvel identifiant. Aucune valeur secrète n'y figure, seulement Definis.
type formulaireDonnees struct {
	Identifiant
	Champs                 []string // colonnes, dans l'ordre
	Portees                []string
	Sites, Boitiers, Ports []cible
}

// cleDePort rend la valeur d'un port dans la liste : "<boîtier>/<port>".
func cleDePort(boitier int64, port string) string {
	return strconv.FormatInt(boitier, 10) + "/" + port
}

// ValeurPort rend la valeur de l'identifiant dans la liste des ports.
func (i Identifiant) ValeurPort() string {
	if i.Portee != PorteePort {
		return ""
	}
	return cleDePort(i.BoitierID, i.Port)
}

func liste(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	l, err := lister(r.Context(), d, app.UtilisateurDe(r.Context()))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(r.Context(), "credentials.list.title"), Nav: "reglages",
		Donnees: struct {
			Liste  []Identifiant
			Champs []string
		}{l, colonnes()}})
}

func colonnes() []string {
	c := make([]string, len(champs))
	for k, ch := range champs {
		c[k] = ch.Colonne
	}
	return c
}

// listes lit les cibles proposées (sites, boîtiers non révoqués, ports).
func listes(ctx context.Context, d *app.Deps, f *formulaireDonnees) error {
	f.Champs = colonnes()
	f.Portees = []string{PorteeGlobal, PorteeSite, PorteeBoitier, PorteePort}
	lire := func(q string, dest *[]cible) error {
		rows, err := d.DB.QueryContext(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c cible
			if err := rows.Scan(&c.Valeur, &c.Libelle); err != nil {
				return err
			}
			*dest = append(*dest, c)
		}
		return rows.Err()
	}
	if err := lire(`SELECT id, nom FROM sites ORDER BY nom COLLATE NOCASE`, &f.Sites); err != nil {
		return err
	}
	if err := lire(`SELECT id, nom FROM boitiers WHERE revoque_le IS NULL ORDER BY nom COLLATE NOCASE`, &f.Boitiers); err != nil {
		return err
	}
	return lire(`SELECT p.boitier_id || '/' || p.port_id, b.nom || ' · ' || p.port_id || IFNULL(' · ' || NULLIF(p.nom, ''), '')
		FROM ports_console p JOIN boitiers b ON b.id = p.boitier_id WHERE b.revoque_le IS NULL
		ORDER BY b.nom COLLATE NOCASE, p.port_id`, &f.Ports)
}

// afficherFormulaire rend le formulaire (code 400 et message sur erreur).
func afficherFormulaire(w http.ResponseWriter, r *http.Request, d *app.Deps, f formulaireDonnees, erreur error) {
	if err := listes(r.Context(), d, &f); err != nil {
		erreurInterne(w, r, err)
		return
	}
	titre := i18n.TC(r.Context(), "credentials.new.title")
	if f.ID != 0 {
		titre = f.Nom
	}
	p := ui.Page{Titre: titre, Nav: "reglages", Donnees: f}
	if erreur != nil {
		p.Code = http.StatusBadRequest
		p.Message = i18n.TC(r.Context(), "credentials.error.name_required")
		if errors.Is(erreur, ErrPortee) {
			p.Message = i18n.TC(r.Context(), "credentials.error.scope")
		}
	}
	ui.Afficher(w, r, gabarits, "formulaire", p)
}

// lireFormulaire lit description et valeurs postées. Les valeurs ne
// repartent jamais vers un gabarit.
func lireFormulaire(r *http.Request) (Identifiant, map[string]string, []string) {
	i := Identifiant{Nom: r.PostFormValue("nom"), Portee: r.PostFormValue("portee")}
	i.SiteID, _ = strconv.ParseInt(r.PostFormValue("site"), 10, 64)
	i.BoitierID, _ = strconv.ParseInt(r.PostFormValue("boitier"), 10, 64)
	if i.Portee == PorteePort {
		b, p, _ := strings.Cut(r.PostFormValue("port"), "/")
		i.BoitierID, _ = strconv.ParseInt(b, 10, 64)
		i.Port = p
	}
	v := map[string]string{}
	var effacer []string
	for _, c := range champs {
		v[c.Cle] = r.PostFormValue(c.Colonne)
		if c.Colonne != "cle_ssh" {
			v[c.Cle] = strings.TrimSpace(v[c.Cle])
		}
		if r.PostFormValue("effacer_"+c.Colonne) != "" {
			effacer = append(effacer, c.Cle)
		}
	}
	return i, v, effacer
}

func pageNouveau(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: Identifiant{Portee: PorteeGlobal}}, nil)
}

func creerPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	i, v, _ := lireFormulaire(r)
	_, err := creer(r.Context(), d, app.UtilisateurDe(r.Context()), i, v)
	if errors.Is(err, ErrNomVide) || errors.Is(err, ErrPortee) {
		afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: i}, err)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/credentials", http.StatusSeeOther)
}

// lireID rend l'identifiant de l'URL, non retiré.
func lireID(w http.ResponseWriter, r *http.Request, d *app.Deps) (Identifiant, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		err = ErrIntrouvable
	} else {
		var i Identifiant
		if i, err = lire(r.Context(), d, id); err == nil {
			return i, true
		}
	}
	if errors.Is(err, ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "credentials.error.not_found"))
	} else {
		erreurInterne(w, r, err)
	}
	return Identifiant{}, false
}

func pageModifier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if i, ok := lireID(w, r, d); ok {
		afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: i}, nil)
	}
}

func enregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ancien, ok := lireID(w, r, d)
	if !ok {
		return
	}
	i, v, effacer := lireFormulaire(r)
	err := modifier(r.Context(), d, app.UtilisateurDe(r.Context()), ancien.ID, i, v, effacer)
	if errors.Is(err, ErrNomVide) || errors.Is(err, ErrPortee) {
		i.ID, i.Definis = ancien.ID, ancien.Definis
		afficherFormulaire(w, r, d, formulaireDonnees{Identifiant: i}, err)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/credentials", http.StatusSeeOther)
}

func retirerPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	i, ok := lireID(w, r, d)
	if !ok {
		return
	}
	if err := retirer(r.Context(), d, app.UtilisateurDe(r.Context()), i.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/credentials", http.StatusSeeOther)
}

// erreurInterne journalise err (jamais une valeur : les erreurs du coffre
// n'en portent pas) et rend une page 500.
func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("identifiants: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
