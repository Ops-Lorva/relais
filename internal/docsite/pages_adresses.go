package docsite

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/outils"
)

// bloc est une tranche du plan d'un réseau : les adresses d'un même /24.
type bloc struct {
	Prefixe string
	Cases   []caseAdresse
}

// caseAdresse est une case du plan : l'adresse et son dernier octet.
type caseAdresse struct {
	Adresse
	Dernier string
}

// blocs découpe le plan par /24.
func blocs(plan []Adresse) []bloc {
	var l []bloc
	for _, a := range plan {
		k := strings.LastIndexByte(a.Adresse, '.')
		prefixe, dernier := a.Adresse[:k+1], a.Adresse[k+1:]
		if len(l) == 0 || l[len(l)-1].Prefixe != prefixe {
			l = append(l, bloc{Prefixe: prefixe})
		}
		b := &l[len(l)-1]
		b.Cases = append(b.Cases, caseAdresse{a, dernier})
	}
	return l
}

type reseauVueDonnees struct {
	Tete   fiche.TeteSite
	Site   site
	Reseau Reseau
	O      Occupation
	Blocs  []bloc
	// Adresse, Libelle : la saisie de la réservation.
	Adresse, Libelle string
	Ecrit            bool
	// Releve : le dernier relevé ; Boitiers : ceux qui peuvent en mener un
	// (vide sans le droit des outils) ; EnCours : adresse du relevé en
	// cours, vide sinon.
	Releve releve
	// Vue : la liste montrée sous le plan, « releve » (adresses vues, non
	// documentées) ou « adresses » (adresses documentées).
	Vue      string
	Relever  bool
	Boitiers []boitierChoix
	EnCours  string
}

func afficherReseauVue(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x Reseau, adresse, libelle string, erreur error) {
	ctx := r.Context()
	equipements, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	reservations, err := Reservations(ctx, d, x.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v, err := lireReleve(ctx, d, x)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	o := Occuper(x, equipements, reservations, v.Hotes)
	u := app.UtilisateurDe(ctx)
	donnees := reseauVueDonnees{Site: s, Reseau: x, O: o, Blocs: blocs(o.Plan), Adresse: adresse, Libelle: libelle,
		Ecrit: u.Peut(droits.SiteDocumenter), Releve: v, Relever: relevable(x) && u.Peut(droits.OutilsLancer)}
	donnees.Vue = r.URL.Query().Get("vue")
	if donnees.Vue != "releve" && donnees.Vue != "adresses" {
		donnees.Vue = "adresses"
		if len(o.Releve) > 0 {
			donnees.Vue = "releve"
		}
	}
	if !v.Existe {
		donnees.Vue = "adresses"
	}
	if donnees.Relever {
		if donnees.Boitiers, err = boitiersEnLigne(ctx, d, s.ID); err != nil {
			erreurInterne(w, r, err)
			return
		}
		b, e, ok, err := outils.ScanEnCours(ctx, d, s.ID, x.SousReseau)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if ok {
			donnees.EnCours = "/devices/" + strconv.FormatInt(b, 10) + "/tools/runs/" + e
		}
	}
	afficherFormulaire(w, r, d, "reseau-vue", x.Nom, s, func(t fiche.TeteSite) any {
		donnees.Tete = t
		return donnees
	}, erreur)
}

// reseauVue sert la page d'un réseau : sa charge, chaque adresse et les
// réservations.
func reseauVue(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x, err := lireReseau(r.Context(), d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	afficherReseauVue(w, r, d, s, x, r.URL.Query().Get("a"), "", nil)
}

func adresseReserver(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x, err := lireReseau(r.Context(), d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	adresse, libelle := r.PostFormValue("adresse"), r.PostFormValue("libelle")
	err = reserver(r.Context(), d, app.UtilisateurDe(r.Context()), s, x, adresse, libelle)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherReseauVue(w, r, d, s, x, adresse, libelle, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.Chemin()+"/"+strconv.FormatInt(x.ID, 10), http.StatusSeeOther)
	}
}

func adresseLiberer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x, err := lireReseau(r.Context(), d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("rid"), 10, 64)
	if err := liberer(r.Context(), d, app.UtilisateurDe(r.Context()), s, x, id); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.Chemin()+"/"+strconv.FormatInt(x.ID, 10), http.StatusSeeOther)
}

// releveCreer crée d'un coup la fiche des adresses cochées du relevé
// (ou de la seule adresse du bouton d'une ligne), avec l'adresse,
// l'adresse MAC, le fabricant et le nom lus ; le type se déduit du
// fabricant quand il ne fait qu'une sorte d'équipement, « autre » sinon.
// Une adresse qui n'est pas dans le relevé, ou déjà documentée, est
// ignorée.
func releveCreer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	x, err := lireReseau(ctx, d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	v, err := lireReleve(ctx, d, x)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	equipements, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		introuvable(w, r)
		return
	}
	voulues := map[string]bool{}
	if seule := r.PostFormValue("seule"); seule != "" {
		voulues[seule] = true
	} else {
		for _, a := range r.PostForm["a"] {
			voulues[a] = true
		}
	}
	u := app.UtilisateurDe(ctx)
	for _, a := range Occuper(x, equipements, nil, v.Hotes).Releve {
		if !voulues[a.Adresse] {
			continue
		}
		e := Equipement{SiteID: s.ID, Type: typeDuFabricant(a.Fabricant), Nom: a.Nom, Adresse: a.Adresse, Marque: a.Fabricant}
		if e.Nom == "" {
			e.Nom = a.Adresse
		}
		if m, err := net.ParseMAC(a.MAC); err == nil && len(m) == 6 {
			e.MAC = a.MAC
		}
		if _, err := ecrireEquipement(ctx, d, u, s, e); err != nil {
			echec(w, r, err)
			return
		}
	}
	http.Redirect(w, r, s.Chemin()+"/"+strconv.FormatInt(x.ID, 10), http.StatusSeeOther)
}

// ligneReseau est une ligne de la liste des réseaux : le réseau et sa
// charge.
type ligneReseau struct {
	Reseau
	O Occupation
}
