package docsite

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	// Blocs : le /24 montré du plan ; Bloc : son rang, de 1 à NbBlocs ;
	// Prec, Suiv : rang des voisins, 0 au bout.
	Blocs                     []bloc
	Bloc, NbBlocs, Prec, Suiv int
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
	// Modif : la fenêtre de modification du réseau.
	Modif saisieReseau
}

func afficherReseauVue(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x Reseau, adresse, libelle string, modif saisieReseau, erreur error) {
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
	tous := blocs(o.Plan)
	rang := 1
	if n, err := strconv.Atoi(r.FormValue("b")); err == nil && n >= 1 && n <= len(tous) {
		rang = n
	} else if k := strings.LastIndexByte(adresse, '.'); k > 0 {
		// Sans rang demandé : le /24 de l'adresse à réserver.
		for i, b := range tous {
			if b.Prefixe == adresse[:k+1] {
				rang = i + 1
			}
		}
	}
	donnees := reseauVueDonnees{Site: s, Reseau: x, O: o, Adresse: adresse, Libelle: libelle,
		Ecrit: u.Peut(droits.SiteDocumenter), Releve: v, Relever: relevable(x) && u.Peut(droits.OutilsLancer), Modif: modif}
	if len(tous) > 0 {
		donnees.Blocs, donnees.Bloc, donnees.NbBlocs = tous[rang-1:rang], rang, len(tous)
		donnees.Prec = rang - 1
		if rang < len(tous) {
			donnees.Suiv = rang + 1
		}
	}
	donnees.Vue = r.URL.Query().Get("vue")
	if donnees.Vue != "releve" && donnees.Vue != "adresses" {
		donnees.Vue = "adresses"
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
	afficherReseauVue(w, r, d, s, x, r.URL.Query().Get("a"), "", saisieDuReseau(x, false), nil)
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
	nombre := 1
	if v := strings.TrimSpace(r.PostFormValue("nombre")); v != "" {
		if nombre, err = strconv.Atoi(v); err != nil {
			nombre = 0
		}
	}
	err = reserver(r.Context(), d, app.UtilisateurDe(r.Context()), s, x, adresse, libelle, nombre)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherReseauVue(w, r, d, s, x, adresse, libelle, saisieDuReseau(x, false), err)
	case err != nil:
		echec(w, r, err)
	default:
		cible := s.Chemin() + "/" + strconv.FormatInt(x.ID, 10)
		if n, err := strconv.Atoi(r.PostFormValue("b")); err == nil && n > 1 {
			cible += "?b=" + strconv.Itoa(n)
		}
		http.Redirect(w, r, cible, http.StatusSeeOther)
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
		marque := marqueCourte(a.Fabricant)
		e := Equipement{SiteID: s.ID, Type: typeDuReleve(a.Fabricant, a.Ports, a.Genre, a.Description), Nom: nomDuReleve(a.Nom), Adresse: a.Adresse,
			Marque: marque, Modele: modeleAnnonce(a.Description, marque, a.Genre)}
		if a.Etat == EtatPasserelle {
			e.Type = "routeur"
		}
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

// releveOublier sert POST /sites/{id}/networks/{oid}/survey/forget :
// écarte du relevé l'adresse du bouton (« oublier »), sinon les adresses
// cochées. Seules celles vues et sans fiche s'oublient.
func releveOublier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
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
	if seule := r.PostFormValue("oublier"); seule != "" {
		voulues[seule] = true
	} else {
		for _, a := range r.PostForm["a"] {
			voulues[a] = true
		}
	}
	u := app.UtilisateurDe(ctx)
	for _, a := range Occuper(x, equipements, nil, v.Hotes).Releve {
		if !voulues[a.Adresse] || a.EquipementID != 0 {
			continue
		}
		if _, err := d.DB.ExecContext(ctx, `INSERT INTO site_adresses_oubliees (reseau_id, adresse, oublie_le) VALUES (?, ?, ?)
			ON CONFLICT (reseau_id, adresse) DO UPDATE SET oublie_le = excluded.oublie_le`, x.ID, a.Adresse, time.Now().Unix()); err != nil {
			erreurInterne(w, r, err)
			return
		}
		noter(ctx, d, u, "journal.site_address_forgotten", a.Adresse+" · "+x.Nom, s)
	}
	http.Redirect(w, r, s.Chemin()+"/"+strconv.FormatInt(x.ID, 10)+"?vue=releve", http.StatusSeeOther)
}

// ligneReseau est une ligne de la liste des réseaux : le réseau et sa
// charge.
type ligneReseau struct {
	Reseau
	O Occupation
}
