package docsite

import (
	"errors"
	"github.com/Ops-Lorva/relais/internal/modeles"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// CheminEquipements rend l'adresse de l'onglet Équipements du site.
func (s site) CheminEquipements() string {
	return "/sites/" + strconv.FormatInt(s.ID, 10) + "/equipment"
}

// ligneEquipement est une ligne de la liste : l'équipement et le réseau
// du site qui contient son adresse.
type ligneEquipement struct {
	Equipement
	Reseau Reseau
	// Reseaux : les réseaux de toutes ses adresses, pour le filtre.
	Reseaux []int64
	// Lieux : chacune de ses adresses et ce qui la situe (réseau du site,
	// à défaut nom de l'interface).
	Lieux []adresseSituee
}

// adresseSituee est une adresse d'un équipement et ce qui la situe.
type adresseSituee struct{ Adresse, Lieu string }

// typeCompte est une puce du filtre par type : le genre et son nombre
// d'équipements.
type typeCompte struct {
	Genre string
	N     int
}

type equipementsDonnees struct {
	Tete   fiche.TeteSite
	Site   site
	Lignes []ligneEquipement
	// Types, Marques, Reseaux : les valeurs des filtres de la liste.
	Types   []typeCompte
	Marques []string
	Reseaux []Reseau
	// Nouveau : la fenêtre de création (nom, type, marque, modèle,
	// adresse) ; Ouverte : rendue ouverte par le serveur. Choix et
	// suggestions : vides sans le droit de documenter.
	Nouveau          Equipement
	Ouverte          bool
	TypesFormulaire  []string
	MarquesProposees []string
	ModelesCatalogue []modeles.Nom
}

func equipementsPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	afficherEquipements(w, r, d, s, Equipement{Type: Types[0]}, r.URL.Query().Get("add") == "1", nil)
}

// afficherEquipements rend la liste des équipements ; ouverte : la
// fenêtre de création est rendue ouverte, avec la saisie nouveau.
func afficherEquipements(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, nouveau Equipement, ouverte bool, erreur error) {
	ctx := r.Context()
	l, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	reseaux, err := Reseaux(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	x := equipementsDonnees{Site: s, Reseaux: reseaux, Nouveau: nouveau}
	x.Lignes = make([]ligneEquipement, len(l))
	comptes := map[string]int{}
	for k, e := range l {
		x.Lignes[k] = ligneEquipement{Equipement: e, Reseau: ReseauDe(reseaux, e.Adresse)}
		for _, a := range e.Adresses() {
			n := ReseauDe(reseaux, a)
			if n.ID != 0 && !slices.Contains(x.Lignes[k].Reseaux, n.ID) {
				x.Lignes[k].Reseaux = append(x.Lignes[k].Reseaux, n.ID)
			}
			lieu := n.Nom
			if lieu == "" {
				for _, i := range e.Interfaces {
					if i.Adresse == a {
						lieu = i.Nom
						break
					}
				}
			}
			x.Lignes[k].Lieux = append(x.Lignes[k].Lieux, adresseSituee{a, lieu})
		}
		g := e.Genre()
		if comptes[g] == 0 {
			x.Types = append(x.Types, typeCompte{Genre: g})
		}
		comptes[g]++
		if e.Marque != "" && !slices.Contains(x.Marques, e.Marque) {
			x.Marques = append(x.Marques, e.Marque)
		}
	}
	for k := range x.Types {
		x.Types[k].N = comptes[x.Types[k].Genre]
	}
	slices.Sort(x.Marques)
	// Les types dans l'ordre du formulaire.
	slices.SortFunc(x.Types, func(a, b typeCompte) int {
		return slices.Index(TypesFormulaire, a.Genre) - slices.Index(TypesFormulaire, b.Genre)
	})
	if app.UtilisateurDe(ctx).Peut(droits.SiteDocumenter) {
		x.Ouverte, x.TypesFormulaire = ouverte, TypesFormulaire
		if x.ModelesCatalogue, err = modeles.Choix(ctx, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
		// Les marques du site, puis celles du catalogue.
		x.MarquesProposees = slices.Clone(x.Marques)
		for _, n := range x.ModelesCatalogue {
			if !slices.ContainsFunc(x.MarquesProposees, func(m string) bool { return strings.EqualFold(m, n.Marque) }) {
				x.MarquesProposees = append(x.MarquesProposees, n.Marque)
			}
		}
	}
	afficherFormulaire(w, r, d, "equipements", s.Nom, s, func(t fiche.TeteSite) any {
		t.Onglet = "equipment"
		x.Tete = t
		return x
	}, erreur)
}

// cible est une entrée de la liste « branché sur » : la face d'un autre
// équipement du site. Valeur : « id:face ».
type cible struct {
	Valeur, Nom, Face string
	// Double : l'équipement a deux faces, la face se nomme.
	Double bool
}

type equipementDonnees struct {
	Tete         fiche.TeteSite
	Site         site
	E            Equipement
	Interfaces   []ligneInterface
	Ports        string // la saisie du nombre de ports
	Types        []string
	Connecteurs  []string
	Modes        []string
	Identifiants []Choix
	Reseaux      []Reseau
	Reseau       Reseau
	LignesPorts  []Port
	Cibles       []cible
	Double       bool // panneau : faces avant et arrière
	// Vu : ce que le dernier relevé du réseau de l'équipement en a lu.
	Vu struct {
		Existe  bool
		Le      int64
		PortsLe int64
		MAC     string
		Ports   string
		Ouverts []portOuvert
		Chemin  string
	}
	// ModelesCatalogue : les modèles des marques suivies ; Image : une
	// image de la face avant du modèle choisi est gardée.
	ModelesCatalogue []modeles.Nom
	MarquesCatalogue []string // les marques suivies
	Image            bool
	Ecrit            bool
}

// portOuvert est un port réseau vu ouvert par un relevé ; Service : son
// usage courant, vide s'il n'en a pas de notoire.
type portOuvert struct {
	Numero  int
	Service string
}

// servicesConnus : l'usage courant des ports les plus rencontrés sur un
// réseau de site.
var servicesConnus = map[int]string{
	21: "FTP", 22: "SSH", 23: "Telnet", 25: "SMTP", 53: "DNS", 69: "TFTP", 80: "HTTP", 123: "NTP", 161: "SNMP",
	443: "HTTPS", 445: "SMB", 554: "RTSP", 631: "IPP", 1883: "MQTT", 3389: "RDP", 5060: "SIP", 8080: "HTTP", 8443: "HTTPS", 9100: "JetDirect",
}

// portsOuverts range les ports d'un relevé, avec leur usage courant.
func portsOuverts(l []int) []portOuvert {
	t := make([]portOuvert, len(l))
	for k, p := range l {
		t[k] = portOuvert{p, servicesConnus[p]}
	}
	return t
}

// Valeur rend la valeur de liste du lien (« id:face »), vide sans lien.
func (l Lien) Valeur() string {
	if l.ID == 0 {
		return ""
	}
	return strconv.FormatInt(l.ID, 10) + ":" + l.Face
}

func afficherEquipement(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, e Equipement, ports string, erreur error) {
	ctx := r.Context()
	x := equipementDonnees{Site: s, E: e, Ports: ports, Types: TypesFormulaire, Connecteurs: Connecteurs, Modes: Modes, Double: len(Faces(e.Type)) > 1,
		Ecrit: app.UtilisateurDe(ctx).Peut(droits.SiteDocumenter)}
	var err error
	if x.ModelesCatalogue, err = modeles.Choix(ctx, d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, n := range x.ModelesCatalogue {
		if len(x.MarquesCatalogue) == 0 || x.MarquesCatalogue[len(x.MarquesCatalogue)-1] != n.Marque {
			x.MarquesCatalogue = append(x.MarquesCatalogue, n.Marque)
		}
	}
	if e.ModeleRef != "" {
		if m, err := modeles.Lire(ctx, d, e.ModeleRef); err == nil {
			x.Image = m.Avant
		}
	}
	if x.Identifiants, err = identifiantsDuSite(ctx, d, s.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if x.Reseaux, err = Reseaux(ctx, d, s.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	x.Reseau = ReseauDe(x.Reseaux, e.Adresse)
	for _, i := range e.Interfaces {
		x.Interfaces = append(x.Interfaces, ligneInterface{i, ReseauDe(x.Reseaux, i.Adresse)})
	}
	for k := 0; k < interfacesVides; k++ {
		x.Interfaces = append(x.Interfaces, ligneInterface{})
	}
	if e.ID != 0 && x.Reseau.ID != 0 {
		v, err := lireReleve(ctx, d, x.Reseau)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		for _, h := range v.Hotes {
			if h.IP == e.Adresse {
				x.Vu.Existe, x.Vu.Le, x.Vu.PortsLe, x.Vu.MAC, x.Vu.Ports, x.Vu.Chemin = true, v.Le, v.PortsLe, h.MAC, portsTexte(h.Ports), v.Chemin()
				x.Vu.Ouverts = portsOuverts(h.Ports)
			}
		}
	}
	if e.ID != 0 {
		if x.LignesPorts, err = PortsDe(ctx, d, e); err != nil {
			erreurInterne(w, r, err)
			return
		}
		autres, err := Equipements(ctx, d, s.ID)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		for _, a := range autres {
			if a.ID == e.ID || a.Ports == 0 {
				continue
			}
			faces := Faces(a.Type)
			for _, f := range faces {
				x.Cibles = append(x.Cibles, cible{strconv.FormatInt(a.ID, 10) + ":" + f, a.Nom, f, len(faces) > 1})
			}
		}
	}
	titre := e.Nom
	if e.ID == 0 {
		titre = i18n.TC(ctx, "sitedoc.equipment.new")
	}
	afficherFormulaire(w, r, d, "equipement", titre, s, func(t fiche.TeteSite) any {
		t.Onglet = "equipment"
		x.Tete = t
		return x
	}, erreur)
}

// equipementPage sert la fiche d'un équipement : lue par quiconque voit le
// site, écrite avec le droit de documenter. La création demande le droit.
func equipementPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	e := Equipement{Type: Types[0]}
	if id := objet(r); id != 0 {
		var err error
		if e, err = lireEquipement(r.Context(), d, s.ID, id); err != nil {
			echec(w, r, err)
			return
		}
	}
	ports := ""
	if e.Ports != 0 {
		ports = strconv.Itoa(e.Ports)
	}
	afficherEquipement(w, r, d, s, e, ports, nil)
}

func equipementEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	identifiant, _ := strconv.ParseInt(r.PostFormValue("identifiant"), 10, 64)
	ports := entier(r.PostFormValue("ports"))
	if strings.TrimSpace(r.PostFormValue("ports")) == "0" {
		ports = 0
	}
	typ, support := TypeEtSupport(r.PostFormValue("type"))
	e := Equipement{ID: objet(r), SiteID: s.ID, Nom: r.PostFormValue("nom"), Type: typ, Support: support, Variante: VarianteDuChoix(r.PostFormValue("type")),
		Marque: r.PostFormValue("marque"), Modele: r.PostFormValue("modele"), NumeroSerie: r.PostFormValue("numero_serie"),
		Adresse: r.PostFormValue("adresse"), MAC: r.PostFormValue("mac"), Note: r.PostFormValue("note"), Ports: ports, IdentifiantID: identifiant}
	noms, adresses := r.PostForm["if_nom"], r.PostForm["if_adresse"]
	for k := range noms {
		if k < len(adresses) {
			e.Interfaces = append(e.Interfaces, Interface{Nom: noms[k], Adresse: adresses[k]})
		}
	}
	if e.ID < 0 {
		introuvable(w, r)
		return
	}
	// refuser rend une saisie refusée : la liste, fenêtre de création
	// rouverte, si elle vient de là ; la fiche sinon.
	refuser := func(err error) {
		if e.ID == 0 && r.PostFormValue("fenetre") != "" {
			afficherEquipements(w, r, d, s, e, true, err)
			return
		}
		afficherEquipement(w, r, d, s, e, r.PostFormValue("ports"), err)
	}
	// Un modèle saisi qui est au catalogue des marques suivies, nouveau
	// pour cette fiche, donne la marque, le modèle et le nombre de ports.
	var ancien string
	if e.ID > 0 {
		if avant, err := lireEquipement(r.Context(), d, s.ID, e.ID); err == nil {
			ancien = avant.ModeleRef
			// Le modèle n'a pas été touché : la fiche garde le sien.
			if strings.TrimSpace(e.Modele) == avant.Modele {
				e.ModeleRef = ancien
			}
		}
	}
	if slices.Contains(TypesAModele, e.Type) {
		ref, err := modeles.Trouver(r.Context(), d, e.Marque, e.Modele)
		if err != nil {
			echec(w, r, err)
			return
		}
		if ref != "" {
			e.ModeleRef = ref
		}
	} else {
		e.ModeleRef = ""
	}
	modele := modeles.Definition{}
	if e.ModeleRef != "" && e.ModeleRef != ancien {
		x, err := modeles.Choisir(r.Context(), d, e.ModeleRef)
		switch {
		case errors.Is(err, modeles.ErrIntrouvable):
			refuser(ErrSaisie{"sitedoc.error.model"})
			return
		case err != nil:
			log.Printf("docsite: modèle %s : %v", e.ModeleRef, err)
			refuser(ErrSaisie{"sitedoc.error.model_unreachable"})
			return
		}
		modele = x
		e.Marque, e.Modele = x.Marque, x.Modele
		if x.Reference != "" {
			e.Modele = x.Reference
		}
		if len(x.Ports) > 0 {
			e.Ports = len(x.Ports)
		}
	}
	id, err := ecrireEquipement(r.Context(), d, app.UtilisateurDe(r.Context()), s, e)
	if err == nil && e.ModeleRef != ancien {
		err = appliquerModele(r.Context(), d, id, e.Type, modele)
	}
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		refuser(err)
	case err != nil:
		echec(w, r, err)
	default:
		// La fiche : c'est là que se documentent les ports.
		http.Redirect(w, r, s.CheminEquipements()+"/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

// equipementImage sert l'image gardée du modèle de l'équipement.
func equipementImage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	e, err := lireEquipement(r.Context(), d, s.ID, objet(r))
	if err != nil || e.ModeleRef == "" {
		introuvable(w, r)
		return
	}
	face := FaceAvant
	if r.PathValue("face") == "rear" {
		face = FaceArriere
	}
	mime, contenu, err := modeles.Image(r.Context(), d, e.ModeleRef, face)
	if err != nil {
		introuvable(w, r)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(contenu)
}

func equipementRetirer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	if err := retirerEquipement(r.Context(), d, app.UtilisateurDe(r.Context()), s, objet(r)); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.CheminEquipements(), http.StatusSeeOther)
}

// lireLien lit le lien d'une face posté pour le port n : liste « id:face »
// et numéro de port, ou texte libre.
func lireLien(r *http.Request, prefixe string, n string) Lien {
	var l Lien
	if v := r.PostFormValue("v" + prefixe + "_" + n); v != "" {
		id, face, _ := strings.Cut(v, ":")
		l.ID, _ = strconv.ParseInt(id, 10, 64)
		l.Face = face
		l.Port = entier(r.PostFormValue("p" + prefixe + "_" + n))
		if l.ID <= 0 {
			l.ID = -1 // refusé par ecrirePorts
		}
	}
	l.Texte = r.PostFormValue("t" + prefixe + "_" + n)
	return l
}

func portsEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	e, err := lireEquipement(r.Context(), d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	ports := make([]Port, e.Ports)
	for k := range ports {
		n := strconv.Itoa(k + 1)
		reseau, _ := strconv.ParseInt(r.PostFormValue("r_"+n), 10, 64)
		ports[k] = Port{Numero: k + 1, Libelle: r.PostFormValue("l_" + n), ReseauID: reseau, Connecteur: r.PostFormValue("c_" + n), Mode: r.PostFormValue("m_" + n),
			Avant: lireLien(r, "a", n), Arriere: lireLien(r, "b", n)}
	}
	err = ecrirePorts(r.Context(), d, app.UtilisateurDe(r.Context()), s, e, ports)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherEquipement(w, r, d, s, e, strconv.Itoa(e.Ports), err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminEquipements()+"/"+strconv.FormatInt(e.ID, 10), http.StatusSeeOther)
	}
}

// interfacesVides : lignes libres proposées sous les interfaces d'une
// fiche.
const interfacesVides = 2

// ligneInterface est une ligne du tableau des interfaces : l'interface
// et le réseau de son adresse.
type ligneInterface struct {
	Interface
	Reseau Reseau
}
