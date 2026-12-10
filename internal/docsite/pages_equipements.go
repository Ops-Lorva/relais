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
	"github.com/Ops-Lorva/relais/internal/identifiants"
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
// équipement du site. Valeur : « id:face » ; Texte : ce qui se saisit,
// le nom, suivi de la face pour un équipement qui en a deux.
type cible struct {
	Valeur, Nom, Face, Texte string
	// Double : l'équipement a deux faces, la face se nomme.
	Double bool
	Ports  int
}

// ciblesDe rend les faces des équipements de l, hors e et hors ceux sans
// port, à proposer au branchement.
func ciblesDe(r *http.Request, l []Equipement, e Equipement) []cible {
	var c []cible
	for _, a := range l {
		if a.ID == e.ID || a.Ports == 0 {
			continue
		}
		faces := Faces(a.Type)
		for _, f := range faces {
			x := cible{Valeur: strconv.FormatInt(a.ID, 10) + ":" + f, Nom: a.Nom, Face: f, Texte: a.Nom, Double: len(faces) > 1, Ports: a.Ports}
			if x.Double {
				x.Texte += " · " + i18n.TC(r.Context(), "sitedoc.face."+f)
			}
			c = append(c, x)
		}
	}
	return c
}

// texteDuLien rend ce que montre le champ « Branché sur » : le texte de
// la cible, à défaut le nom de l'équipement, ou le texte libre.
func texteDuLien(l Lien, cibles []cible) string {
	if l.ID == 0 {
		return l.Texte
	}
	if k := slices.IndexFunc(cibles, func(c cible) bool { return c.Valeur == l.Valeur() }); k >= 0 {
		return cibles[k].Texte
	}
	return l.Nom
}

// faceLien est le champ « Branché sur » d'une face d'un port de la
// fiche : Champ, la lettre de ses noms de champ (a : avant, b : arrière) ;
// Texte, ce qu'il montre ; Nom, son libellé ; Chemin, la fiche de
// l'équipement branché.
type faceLien struct {
	Champ, Texte, Nom, Chemin string
	Numero                    int
	Lien                      Lien
}

// lignePort est une ligne de port de la fiche, avec ses faces.
type lignePort struct {
	Port
	A, B faceLien
}

// ligneInterface est une interface de la fiche, avec le réseau de son
// adresse.
type ligneInterface struct {
	Interface
	Reseau Reseau
}

// uniteMini est une ligne de la mini-élévation de la fiche : une unité de
// la baie et ce qui l'occupe (Hauteur unités à partir de Ligne).
type uniteMini struct {
	U, Ligne, Hauteur int
	Nom               string
	ID                int64
	Moi, Reserve      bool
}

type equipementDonnees struct {
	Tete         fiche.TeteSite
	Site         site
	E            Equipement
	Types        []string
	Connecteurs  []string
	Modes        []string
	Supports     []string
	Identifiants []Choix
	Reseaux      []Reseau
	Reseau       Reseau
	Interfaces   []ligneInterface
	LignesPorts  []lignePort
	Cibles       []cible
	Double       bool // panneau : faces avant et arrière, support par port
	// Mini : les unités voisines de l'équipement dans sa baie (Unites :
	// leurs numéros), du haut vers le bas.
	Mini   []uniteMini
	Unites []uniteMini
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
	// Valeurs : les champs de l'identifiant de la fiche, à révéler ; vide
	// sans identifiant ou sans le droit de voir les valeurs.
	Valeurs identifiants.BlocValeurs
	Image   bool
	Ecrit   bool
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

// voisinesMax : unités montrées au-dessus et au-dessous de l'équipement
// dans la mini-élévation.
const voisinesMax = 2

// miniElevation rend les unités de la baie b autour de l'équipement e,
// du haut vers le bas : équipements, espaces réservés, unités libres.
func miniElevation(e Equipement, b Baie, l []Equipement, reserves []Reserve) (lignes []uniteMini, unites []uniteMini) {
	haut, bas := min(b.Hauteur, e.HautU()+voisinesMax), max(1, e.PositionU-voisinesMax)
	ligne := func(u int) int { return haut - u + 1 }
	for u := haut; u >= bas; u-- {
		unites = append(unites, uniteMini{U: u, Ligne: ligne(u)})
	}
	for u := haut; u >= bas; u-- {
		x := uniteMini{U: u, Ligne: ligne(u), Hauteur: 1}
		occupe := false
		for _, a := range l {
			if a.BaieID == b.ID && u >= a.PositionU && u <= a.HautU() {
				occupe = true
				if u == min(a.HautU(), haut) {
					x.Nom, x.ID, x.Moi = a.Nom, a.ID, a.ID == e.ID
					x.Hauteur = u - max(a.PositionU, bas) + 1
					lignes = append(lignes, x)
				}
			}
		}
		for _, r := range reserves {
			if u >= r.PositionU && u <= r.PositionU+r.HauteurU-1 {
				occupe = true
				if u == min(r.PositionU+r.HauteurU-1, haut) {
					x.Nom, x.Reserve = r.Libelle, true
					x.Hauteur = u - max(r.PositionU, bas) + 1
					lignes = append(lignes, x)
				}
			}
		}
		if !occupe {
			lignes = append(lignes, x)
		}
	}
	return lignes, unites
}

func afficherEquipement(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, e Equipement, erreur error) {
	ctx := r.Context()
	x := equipementDonnees{Site: s, E: e, Types: TypesFormulaire, Connecteurs: Connecteurs, Modes: Modes, Supports: Supports, Double: len(Faces(e.Type)) > 1,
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
	if e.IdentifiantID != 0 && app.UtilisateurDe(ctx).Peut(droits.IdentifiantsVoir) {
		x.Valeurs, _ = identifiants.ValeursDuSite(ctx, d, s.ID, e.IdentifiantID)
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
		ports, err := PortsDe(ctx, d, e)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		autres, err := Equipements(ctx, d, s.ID)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		x.Cibles = ciblesDe(r, autres, e)
		tous := append(slices.Clone(x.Cibles), ciblesDe(r, []Equipement{e}, Equipement{})...)
		nomA, nomB := i18n.TC(ctx, "sitedoc.field.plugged"), i18n.TC(ctx, "sitedoc.face.arriere")
		if x.Double {
			nomA = i18n.TC(ctx, "sitedoc.face.avant")
		}
		face := func(champ, nom string, n int, l Lien) faceLien {
			f := faceLien{Champ: champ, Texte: texteDuLien(l, tous), Nom: nom, Numero: n, Lien: l}
			if l.ID != 0 {
				f.Chemin = s.CheminEquipements() + "/" + strconv.FormatInt(l.ID, 10)
			}
			return f
		}
		for _, p := range ports {
			x.LignesPorts = append(x.LignesPorts, lignePort{p, face("a", nomA, p.Numero, p.Avant), face("b", nomB, p.Numero, p.Arriere)})
		}
		if e.BaieID != 0 {
			b, err := lireBaie(ctx, d, s.ID, e.BaieID)
			if err != nil {
				erreurInterne(w, r, err)
				return
			}
			reserves, err := Reserves(ctx, d, b.ID)
			if err != nil {
				erreurInterne(w, r, err)
				return
			}
			x.Mini, x.Unites = miniElevation(e, b, autres, reserves)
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
	afficherEquipement(w, r, d, s, e, nil)
}

// identifiantPoste rend l'identifiant choisi sur la fiche : par son nom
// (champ de recherche identifiant_nom ; l'actuel, posté dans identifiant,
// reste s'il porte ce nom), ou par son numéro sans ce champ. Un nom
// inconnu rend -1, refusé à l'écriture.
func identifiantPoste(r *http.Request, d *app.Deps, s site) (int64, error) {
	actuel, _ := strconv.ParseInt(r.PostFormValue("identifiant"), 10, 64)
	if _, ok := r.PostForm["identifiant_nom"]; !ok {
		return actuel, nil
	}
	nom := strings.TrimSpace(r.PostFormValue("identifiant_nom"))
	if nom == "" {
		return 0, nil
	}
	l, err := identifiantsDuSite(r.Context(), d, s.ID)
	if err != nil {
		return 0, err
	}
	if k := slices.IndexFunc(l, func(c Choix) bool { return c.ID == actuel && strings.EqualFold(c.Nom, nom) }); k >= 0 {
		return actuel, nil
	}
	if k := slices.IndexFunc(l, func(c Choix) bool { return strings.EqualFold(c.Nom, nom) }); k >= 0 {
		return l[k].ID, nil
	}
	return -1, nil
}

func equipementEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		introuvable(w, r)
		return
	}
	identifiant, err := identifiantPoste(r, d, s)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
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
	// rouverte, si elle vient de là ; la fiche sinon, avec la saisie.
	refuser := func(err error) {
		if e.ID == 0 && r.PostFormValue("fenetre") != "" {
			afficherEquipements(w, r, d, s, e, true, err)
			return
		}
		if avant, err := lireEquipement(r.Context(), d, s.ID, e.ID); err == nil {
			e.Interfaces, e.AdressesPorts, e.Adresse, e.Ports, e.BaieID, e.Baie, e.PositionU, e.HauteurU, e.Branches =
				avant.Interfaces, avant.AdressesPorts, avant.Adresse, avant.Ports, avant.BaieID, avant.Baie, avant.PositionU, avant.HauteurU, avant.Branches
		}
		afficherEquipement(w, r, d, s, e, err)
	}
	// Un modèle saisi qui est au catalogue des marques suivies, nouveau
	// pour cette fiche, donne la marque, le modèle et le nombre de ports.
	var ancien string
	if e.ID > 0 {
		avant, err := lireEquipement(r.Context(), d, s.ID, e.ID)
		if err != nil {
			echec(w, r, err)
			return
		}
		ancien = avant.ModeleRef
		// Le modèle n'a pas été touché : la fiche garde le sien.
		if strings.TrimSpace(e.Modele) == avant.Modele {
			e.ModeleRef = ancien
		}
		// Les ports se comptent dans leur liste ; la fiche les garde.
		if _, ok := r.PostForm["ports"]; !ok {
			e.Ports = avant.Ports
		}
	}
	if identifiant < 0 {
		refuser(ErrSaisie{"sitedoc.error.credential"})
		return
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
			// Changer de modèle ne perd rien : les ports déjà documentés
			// au-delà de ceux du modèle restent.
			if n, err := dernierPortDocumente(r.Context(), d, e.ID); err != nil {
				echec(w, r, err)
				return
			} else if n > e.Ports {
				e.Ports = n
			}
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

// lireLien lit le lien d'une face posté pour le port n. Le champ de
// recherche (na_, nb_) nomme un équipement du site (son Texte de cible) et
// le port (pa_, pb_), qui vaut 1 s'il est omis pour un équipement à un
// seul port ; ce qui ne nomme aucune cible reste en texte libre, le port
// à la suite. Le lien affiché (va_, vb_ : « id:face ») est gardé tant que
// le texte est le sien, même si deux équipements portent ce nom. Sans
// champ de recherche : va_ et le texte libre ta_, tb_.
func lireLien(r *http.Request, prefixe, n string, cibles []cible) Lien {
	var l Lien
	port := strings.TrimSpace(r.PostFormValue("p" + prefixe + "_" + n))
	if _, ok := r.PostForm["n"+prefixe+"_"+n]; ok {
		texte := strings.TrimSpace(r.PostFormValue("n" + prefixe + "_" + n))
		if texte == "" {
			return l
		}
		actuel := r.PostFormValue("v" + prefixe + "_" + n)
		k := slices.IndexFunc(cibles, func(c cible) bool { return c.Valeur == actuel && strings.EqualFold(c.Texte, texte) })
		if k < 0 {
			k = slices.IndexFunc(cibles, func(c cible) bool { return strings.EqualFold(c.Texte, texte) })
		}
		if k < 0 {
			// Le nom seul d'un panneau : sa face avant.
			k = slices.IndexFunc(cibles, func(c cible) bool { return c.Double && c.Face == FaceAvant && strings.EqualFold(c.Nom, texte) })
		}
		if k < 0 {
			l.Texte = strings.TrimSpace(texte + " " + port)
			return l
		}
		id, face, _ := strings.Cut(cibles[k].Valeur, ":")
		l.ID, _ = strconv.ParseInt(id, 10, 64)
		l.Face, l.Port = face, entier(port)
		if port == "" && cibles[k].Ports == 1 {
			l.Port = 1
		}
		return l
	}
	if v := r.PostFormValue("v" + prefixe + "_" + n); v != "" {
		id, face, _ := strings.Cut(v, ":")
		l.ID, _ = strconv.ParseInt(id, 10, 64)
		l.Face = face
		l.Port = entier(port)
		if l.ID <= 0 {
			l.ID = -1 // refusé par ecrirePorts
		}
	}
	l.Texte = r.PostFormValue("t" + prefixe + "_" + n)
	return l
}

// ajoutMax borne les ports ajoutés d'un coup.
const ajoutMax = PortsMax

// portsEnregistrer reçoit la liste « Ports et interfaces » : ports (x_N :
// retiré), interfaces (interfaces : leur nombre ; inom_K, ilib_K, iadr_K,
// ix_K : retirée), la ligne principale (principale : « iK » ou « pN »).
// Sans le nombre des interfaces, elles restent telles quelles. Le bouton
// ajout ajoute ensuite des ports (ajout_n, de support ajout_s) ou une
// interface (ajout_nom) : la liste revient avec, enregistrée.
func portsEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := lireEquipement(ctx, d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		introuvable(w, r)
		return
	}
	autres, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	cibles := ciblesDe(r, autres, e)
	// La saisie d'un lien vers un port de l'équipement lui-même : ses
	// propres faces sont aussi des cibles.
	cibles = append(cibles, ciblesDe(r, []Equipement{e}, Equipement{})...)
	x := SaisiePorts{Principale: e.Adresse, Interfaces: e.Interfaces}
	principale := r.PostFormValue("principale")
	if _, ok := r.PostForm["interfaces"]; ok {
		x.Interfaces = nil
		for k := range min(entier(r.PostFormValue("interfaces")), interfacesMax) {
			n := strconv.Itoa(k)
			i := Interface{Nom: r.PostFormValue("inom_" + n), Libelle: r.PostFormValue("ilib_" + n), Adresse: r.PostFormValue("iadr_" + n)}
			if r.PostFormValue("ix_"+n) != "" {
				continue
			}
			if principale == "i"+n {
				x.Principale = i.Adresse
			}
			x.Interfaces = append(x.Interfaces, i)
		}
	}
	for k := range e.Ports {
		n := strconv.Itoa(k + 1)
		if r.PostFormValue("x_"+n) != "" {
			continue
		}
		reseau, _ := strconv.ParseInt(r.PostFormValue("r_"+n), 10, 64)
		var tagues []int64
		for _, x := range r.PostForm["t_"+n] {
			if id, err := strconv.ParseInt(x, 10, 64); err == nil {
				tagues = append(tagues, id)
			}
		}
		p := Port{Numero: k + 1, Libelle: r.PostFormValue("l_" + n), ReseauID: reseau, Tagues: tagues, Connecteur: r.PostFormValue("c_" + n), Mode: r.PostFormValue("m_" + n),
			Support: r.PostFormValue("s_" + n), Adresse: r.PostFormValue("ad_" + n), Avant: lireLien(r, "a", n, cibles), Arriere: lireLien(r, "b", n, cibles)}
		if principale == "p"+n {
			x.Principale = p.Adresse
		}
		x.Ports = append(x.Ports, p)
	}
	switch r.PostFormValue("ajout") {
	case "ports":
		n := entier(r.PostFormValue("ajout_n"))
		if n < 1 || n > ajoutMax {
			afficherEquipement(w, r, d, s, e, ErrSaisie{"sitedoc.error.ports"})
			return
		}
		support := r.PostFormValue("ajout_s")
		if e.Type == "panneau" && support == "" {
			support = Supports[0]
		}
		for range n {
			x.Ports = append(x.Ports, Port{Support: support})
		}
	case "interface":
		x.Interfaces = append(x.Interfaces, Interface{Nom: r.PostFormValue("ajout_nom")})
	}
	err = ecrirePorts(ctx, d, app.UtilisateurDe(ctx), s, e, x)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherEquipement(w, r, d, s, e, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminEquipements()+"/"+strconv.FormatInt(e.ID, 10)+"#ports", http.StatusSeeOther)
	}
}
