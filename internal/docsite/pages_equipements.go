package docsite

import (
	"errors"
	"github.com/Ops-Lorva/relais/internal/modeles"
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

// CheminEquipements returns the address of the site's Équipements tab.
func (s site) CheminEquipements() string {
	return "/sites/" + strconv.FormatInt(s.ID, 10) + "/equipment"
}

// ligneEquipement is a row of the list: the device and the site's network
// that contains its address.
type ligneEquipement struct {
	Equipement
	Reseau Reseau
	// Reseaux: the networks of all its addresses, for the filter.
	Reseaux []int64
	// Lieux: each of its addresses and what locates it (site network,
	// failing that the interface's name).
	Lieux []adresseSituee
}

// adresseSituee is an address of a device and what locates it.
type adresseSituee struct{ Adresse, Lieu string }

// typeCompte is a chip of the type filter: the genre and its number of
// devices.
type typeCompte struct {
	Genre string
	N     int
}

type equipementsDonnees struct {
	Tete   fiche.TeteSite
	Site   site
	Lignes []ligneEquipement
	// Types, Marques, Reseaux: the values of the list's filters.
	Types   []typeCompte
	Marques []string
	Reseaux []Reseau
	// Nouveau: the creation window (name, type, brand, model, address);
	// Ouverte: returned open by the server. Choices and suggestions: empty
	// without the right to document.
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

// afficherEquipements returns the device list; ouverte: the creation
// window is returned open, with input nouveau.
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
	// The types in form order.
	slices.SortFunc(x.Types, func(a, b typeCompte) int {
		return slices.Index(TypesFormulaire, a.Genre) - slices.Index(TypesFormulaire, b.Genre)
	})
	if app.UtilisateurDe(ctx).Peut(droits.SiteDocumenter) {
		x.Ouverte, x.TypesFormulaire = ouverte, TypesFormulaire
		if x.ModelesCatalogue, err = modeles.Choix(ctx, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
		// The site's brands, then those of the catalog.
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

// cible is an entry of the "branché sur" list: the side of another device
// of the site. Valeur: "id:face"; Texte: what is typed, the name,
// followed by the side for a device that has two.
type cible struct {
	Valeur, Nom, Face, Texte string
	// Double: the device has two sides, the side is named.
	Double bool
	Ports  int
	// e: the device, which names its ports.
	e Equipement
}

// ciblesDe returns the sides of the devices of l, except e and those
// without ports, to offer for plugging.
func ciblesDe(r *http.Request, l []Equipement, e Equipement) []cible {
	var c []cible
	for _, a := range l {
		if a.ID == e.ID || a.Ports == 0 {
			continue
		}
		faces := Faces(a.Type)
		for _, f := range faces {
			x := cible{Valeur: strconv.FormatInt(a.ID, 10) + ":" + f, Nom: a.Nom, Face: f, Texte: a.Nom, Double: len(faces) > 1, Ports: a.Ports, e: a}
			if x.Double {
				x.Texte += " · " + i18n.TC(r.Context(), "sitedoc.face."+f)
			}
			c = append(c, x)
		}
	}
	return c
}

// texteDuLien returns what the "Branché sur" field shows: the target's
// text, failing that the device's name, or the free text.
func texteDuLien(l Lien, cibles []cible) string {
	if l.ID == 0 {
		return l.Texte
	}
	if k := slices.IndexFunc(cibles, func(c cible) bool { return c.Valeur == l.Valeur() }); k >= 0 {
		return cibles[k].Texte
	}
	return l.Nom
}

// faceLien is the "Branché sur" field of a side of a port of the sheet:
// Champ, the letter of its field names (a: front, b: back); Texte, what
// it shows; Nom, its label; Chemin, the sheet of the plugged-in device;
// PortNom, the name of the sheet's port.
type faceLien struct {
	Champ, Texte, Nom, Chemin, PortNom string
	Numero                             int
	Lien                               Lien
}

// lignePort is a port row of the sheet, with its sides. Nom: the port's
// name; Slot: on the first port of a cassette, its slot, which opens a
// group of rows.
type lignePort struct {
	Port
	A, B faceLien
	Nom  string
	Slot *Slot
}

// ligneInterface is an interface of the sheet, with the network of its
// address.
type ligneInterface struct {
	Interface
	Reseau Reseau
}

// uniteMini is a row of the sheet's mini-elevation: a unit of the rack
// and what occupies it (Hauteur units starting at Ligne).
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
	Double       bool // panel: front and back sides, medium per port
	// Modulaire: a panel made of slots; NextSlot: the name offered for the
	// next slot added.
	Modulaire bool
	NextSlot  string
	// Mini: the units neighbouring the device in its rack (Unites: their
	// numbers), from top to bottom.
	Mini   []uniteMini
	Unites []uniteMini
	// Vu: what the last survey of the device's network read of it.
	Vu struct {
		Existe  bool
		Le      int64
		PortsLe int64
		MAC     string
		Ports   string
		Ouverts []portOuvert
		Chemin  string
	}
	// ModelesCatalogue: the templates of the followed brands; Image: an image
	// of the chosen model's front panel is kept.
	ModelesCatalogue []modeles.Nom
	MarquesCatalogue []string // the followed brands
	// Valeurs: the fields of the sheet's credential, to reveal; empty
	// without a credential or without the right to see the values.
	Valeurs identifiants.BlocValeurs
	Image   bool
	Ecrit   bool
	// NAT: a router or firewall, whose sheet switches between its ports and
	// its NAT rules; Tab: the one shown (tabPorts, tabRules). NATWindows:
	// the creation window then each rule's, empty without the right to
	// document. Exposures: the other devices' rules that lead to this one.
	NAT        bool
	Tab        string
	Rules      []NATRule
	NATWindows []natWindow
	Kinds      []string
	Protocols  []string
	Exposures  []Exposure
	// Addresses: the other devices' addresses, offered as inside address.
	Addresses []adresseSituee
}

// portOuvert is a network port seen open by a survey; Service: its usual
// use, empty if it has no well-known one.
type portOuvert struct {
	Numero  int
	Service string
}

// servicesConnus: the usual use of the ports most often met on a site
// network.
var servicesConnus = map[int]string{
	21: "FTP", 22: "SSH", 23: "Telnet", 25: "SMTP", 53: "DNS", 69: "TFTP", 80: "HTTP", 123: "NTP", 161: "SNMP",
	443: "HTTPS", 445: "SMB", 554: "RTSP", 631: "IPP", 1883: "MQTT", 3389: "RDP", 5060: "SIP", 8080: "HTTP", 8443: "HTTPS", 9100: "JetDirect",
}

// portsOuverts sorts the ports of a survey, with their usual use.
func portsOuverts(l []int) []portOuvert {
	t := make([]portOuvert, len(l))
	for k, p := range l {
		t[k] = portOuvert{p, servicesConnus[p]}
	}
	return t
}

// Valeur returns the list value of the link ("id:face"), empty without a
// link.
func (l Lien) Valeur() string {
	if l.ID == 0 {
		return ""
	}
	return strconv.FormatInt(l.ID, 10) + ":" + l.Face
}

// voisinesMax: units shown above and below the device in the
// mini-elevation.
const voisinesMax = 2

// miniElevation returns the units of rack b around device e, from top to
// bottom: devices, reserved spaces, free units.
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
	showEquipment(w, r, d, s, e, nil, erreur)
}

// showEquipment returns the sheet; rule: a NAT rule's refused input, the
// sheet returned on its rules with that rule's window open.
func showEquipment(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, e Equipement, rule *NATRule, erreur error) {
	ctx := r.Context()
	x := equipementDonnees{Site: s, E: e, Types: TypesFormulaire, Connecteurs: Connecteurs, Modes: Modes, Supports: Supports, Double: len(Faces(e.Type)) > 1,
		Modulaire: e.Modular(), NextSlot: "A", Ecrit: app.UtilisateurDe(ctx).Peut(droits.SiteDocumenter)}
	if e.Modular() {
		x.NextSlot = nextSlotName(e.Slots[len(e.Slots)-1].Name)
	}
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
			f := faceLien{Champ: champ, Texte: texteDuLien(l, tous), Nom: nom, Numero: n, Lien: l, PortNom: e.PortName(n)}
			if l.ID != 0 {
				f.Chemin = s.CheminEquipements() + "/" + strconv.FormatInt(l.ID, 10)
			}
			return f
		}
		starts := e.SlotStarts()
		for _, p := range ports {
			l := lignePort{Port: p, A: face("a", nomA, p.Numero, p.Avant), B: face("b", nomB, p.Numero, p.Arriere), Nom: e.PortName(p.Numero)}
			if k := slices.Index(starts, p.Numero); k >= 0 && e.Modular() {
				// Empty slots share their start with the next cassette: the
				// cassette's slot is the last of them.
				for k+1 < len(starts) && starts[k+1] == p.Numero {
					k++
				}
				l.Slot = &e.Slots[k]
			}
			x.LignesPorts = append(x.LignesPorts, l)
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
		if x.Exposures, err = Exposures(ctx, d, e, autres); err != nil {
			erreurInterne(w, r, err)
			return
		}
		if e.CarriesNAT() {
			x.NAT, x.Tab = true, tabPorts
			// vue: in the URL, or posted by the main form from the rules tab.
			if rule != nil || r.FormValue("vue") == tabRules {
				x.Tab = tabRules
			}
			if x.Rules, err = NATRules(ctx, d, e, autres); err != nil {
				erreurInterne(w, r, err)
				return
			}
			if x.Ecrit {
				x.NATWindows, x.Kinds, x.Protocols = natWindows(r, x.Rules, rule), NATKinds, NATProtocols
				for _, a := range autres {
					if a.ID == e.ID {
						continue
					}
					for _, v := range a.Adresses() {
						x.Addresses = append(x.Addresses, adresseSituee{v, a.NomSur(v)})
					}
				}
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

// equipementPage serves a device's sheet: read by anyone who sees the
// site, written with the right to document. Creation requires the right.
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

// identifiantPoste returns the credential chosen on the sheet: by its
// name (search field identifiant_nom; the current one, posted in
// identifiant, stays if it has that name), or by its number without that
// field. An unknown name returns -1, refused on write.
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
	// refuser returns a refused input: the list, creation window reopened, if
	// it comes from there; the sheet otherwise, with the input.
	refuser := func(err error) {
		if e.ID == 0 && r.PostFormValue("fenetre") != "" {
			afficherEquipements(w, r, d, s, e, true, err)
			return
		}
		if avant, err := lireEquipement(r.Context(), d, s.ID, e.ID); err == nil {
			e.Interfaces, e.AdressesPorts, e.Adresse, e.Ports, e.BaieID, e.Baie, e.PositionU, e.HauteurU, e.Branches =
				avant.Interfaces, avant.AdressesPorts, avant.Adresse, avant.Ports, avant.BaieID, avant.Baie, avant.PositionU, avant.HauteurU, avant.Branches
			e.Slots = avant.Slots
		}
		afficherEquipement(w, r, d, s, e, err)
	}
	_, portsPostes := r.PostForm["ports"]
	id, err := saveEquipment(r.Context(), d, app.UtilisateurDe(r.Context()), s, &e, portsPostes)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		refuser(err)
	case err != nil:
		echec(w, r, err)
	case r.PostFormValue("vue") == tabRules && e.CarriesNAT():
		// Saved from the rules tab: back to it.
		e.ID = id
		http.Redirect(w, r, e.CheminRegles(), http.StatusSeeOther)
	default:
		// The sheet: that is where ports are documented.
		http.Redirect(w, r, s.CheminEquipements()+"/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

// equipementImage serves the kept image of the device's model.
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

// lireLien reads the link of a side posted for port n. The search field
// (na_, nb_) names a device of the site (its target Texte) and the port
// (pa_, pb_), which is 1 if omitted for a single-port device; whatever
// names no target stays as free text, the port following. The displayed
// link (va_, vb_: "id:face") is kept as long as the text is its own, even
// if two devices have that name. Without a search field: va_ and the free
// text ta_, tb_.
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
			// A panel's name alone: its front side.
			k = slices.IndexFunc(cibles, func(c cible) bool { return c.Double && c.Face == FaceAvant && strings.EqualFold(c.Nom, texte) })
		}
		if k < 0 {
			l.Texte = strings.TrimSpace(texte + " " + port)
			return l
		}
		id, face, _ := strings.Cut(cibles[k].Valeur, ":")
		l.ID, _ = strconv.ParseInt(id, 10, 64)
		l.Face, l.Port = face, entier(port)
		if cibles[k].e.Modular() {
			l.Port = cibles[k].e.PortNumber(port)
		}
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
		if k := slices.IndexFunc(cibles, func(c cible) bool { return c.Valeur == v }); k >= 0 && cibles[k].e.Modular() {
			l.Port = cibles[k].e.PortNumber(port)
		}
		if l.ID <= 0 {
			l.ID = -1 // refused by ecrirePorts
		}
	}
	l.Texte = r.PostFormValue("t" + prefixe + "_" + n)
	return l
}

// ajoutMax bounds the ports added at once.
const ajoutMax = PortsMax

// portsEnregistrer receives the "Ports et interfaces" list: ports (x_N:
// removed), interfaces (interfaces: their number; inom_K, ilib_K, iadr_K,
// ix_K: removed), the primary line (principale: "iK" or "pN"). Without
// the number of interfaces, they stay as they are. The add button then
// adds ports (ajout_n, with medium ajout_s) or an interface (ajout_nom):
// the list comes back with them, saved.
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
	// Entering a link to a port of the device itself: its own sides are
	// targets too.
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
