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
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// bloc is a slice of a network's map: the addresses of the same /24.
type bloc struct {
	Prefixe string
	Cases   []caseAdresse
}

// caseAdresse is a cell of the map: the address and its last octet.
type caseAdresse struct {
	Adresse
	Dernier string
}

// blocs splits the map by /24.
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
	// Blocs: the /24 of the map shown; Bloc: its rank, from 1 to NbBlocs;
	// Prec, Suiv: rank of the neighbours, 0 at the ends.
	Blocs                     []bloc
	Bloc, NbBlocs, Prec, Suiv int
	// Adresse, Libelle: the reservation's input.
	Adresse, Libelle string
	Ecrit            bool
	// Releve: the last survey; Boitiers: those that can run one (empty
	// without the tools right); EnCours: address of the survey in progress,
	// empty otherwise.
	Releve releve
	// Vue: the list shown under the map, "releve" (addresses seen, not
	// documented) or "adresses" (documented addresses).
	Vue      string
	Relever  bool
	Boitiers []boitierChoix
	EnCours  string
	// Modif: the network's edit window.
	Modif saisieReseau
	// Planifier: the automatic survey can be set (tools right, network
	// that lends itself to a survey or already scheduled); Schedule: its
	// window; ScheduledBox: the name of the scheduled box.
	Planifier    bool
	Schedule     surveyWindow
	ScheduledBox string
}

func afficherReseauVue(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x Reseau, adresse, libelle string, modif saisieReseau, erreur error) {
	afficherReseauVueFenetres(w, r, d, s, x, adresse, libelle, modif, surveyWindow{SurveySchedule: x.Survey}, erreur)
}

// afficherReseauVueAvec shows the network's page with the automatic
// survey's window as given.
func afficherReseauVueAvec(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x Reseau, modif saisieReseau, sched surveyWindow, erreur error) {
	afficherReseauVueFenetres(w, r, d, s, x, "", "", modif, sched, erreur)
}

func afficherReseauVueFenetres(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x Reseau, adresse, libelle string, modif saisieReseau, sched surveyWindow, erreur error) {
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
		// Without a requested rank: the /24 of the address to reserve.
		for i, b := range tous {
			if b.Prefixe == adresse[:k+1] {
				rang = i + 1
			}
		}
	}
	donnees := reseauVueDonnees{Site: s, Reseau: x, O: o, Adresse: adresse, Libelle: libelle,
		Ecrit: u.Peut(droits.SiteDocumenter), Releve: v, Relever: relevable(x) && u.Peut(droits.OutilsLancer), Modif: modif, Schedule: sched}
	donnees.Planifier = u.Peut(droits.OutilsLancer) && (relevable(x) || x.Survey.Enabled())
	if donnees.Planifier {
		if donnees.Schedule.Boxes, err = surveyBoxes(ctx, d, s.ID); err != nil {
			erreurInterne(w, r, err)
			return
		}
		donnees.Schedule.Zone = reglages.Fuseau(ctx, d).String()
	}
	if x.Survey.Enabled() {
		if donnees.ScheduledBox, err = boxName(ctx, d, x.Survey.BoxID); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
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

// reseauVue serves a network's page: its occupancy, each address and the
// reservations.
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

// releveCreer creates at once the sheets of the survey's ticked
// addresses (or of the single address of a row's button), with the
// address, the MAC address, the manufacturer and the name read; the type
// is deduced from the manufacturer when it only makes one kind of device,
// "autre" otherwise. An address that is not in the survey, or already
// documented, is ignored.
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

// releveOublier serves POST /sites/{id}/networks/{oid}/survey/forget:
// discards from the survey the button's address ("oublier"), otherwise
// the ticked addresses. Only those seen and without a sheet can be
// forgotten.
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

// ligneReseau is a row of the network list: the network and its
// occupancy.
type ligneReseau struct {
	Reseau
	O Occupation
}
