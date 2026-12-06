package formulaire

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// Listes lues sur l'équipement (§7.1 bis) : source: interfaces (filtres
// poe, acces, trunk, actifs, « vlan: N », cumulables par virgule) et
// source: vlans. Le hub les tient en mémoire par connexion, le temps d'une
// lecture (executions, refonte 0.7) ; le boîtier, de la dernière exécution
// d'inventaire locale par connexion.
const (
	SourceInterfaces = "interfaces"
	SourceVLANs      = "vlans"
)

// SourceBoitier est la source posée sur le champ d'un paramètre
// « interface du boîtier » (manifeste, boitier: true) quand les
// interfaces du boîtier sont connues : le champ devient une liste,
// validée contre elles.
const SourceBoitier = "boitier"

// OptionInterface rend l'option d'une interface du boîtier : son nom, et
// ses adresses à la suite (« eth0 — 192.168.1.20/24 »).
func OptionInterface(nom string, adresses []string) Option {
	o := Option{Valeur: nom, Libelle: nom}
	if len(adresses) > 0 {
		o.Libelle += " — " + strings.Join(adresses, ", ")
	}
	return o
}

// FraicheurLecture : au-delà, ou sans lecture, le formulaire propose
// « Relire ».
const FraicheurLecture = 15 * time.Minute

// LueSurEquipement dit si la source se lit sur l'équipement.
func LueSurEquipement(source string) bool {
	return source == SourceInterfaces || source == SourceVLANs
}

// LuesSurEquipement dit si m a un champ lu sur l'équipement : son
// formulaire demande alors la connexion en premier.
func LuesSurEquipement(m manifeste.Manifeste) bool {
	return slices.ContainsFunc(m.Parametres, func(p manifeste.Parametre) bool { return LueSurEquipement(p.Source) })
}

// ConnexionChoisie rend la connexion dont lire les listes : la demandée,
// sinon celle proposée par défaut (la seule de la liste) ; "" : aucune.
func ConnexionChoisie(champs []Champ, demandee string) string {
	if demandee = strings.TrimSpace(demandee); demandee != "" {
		return demandee
	}
	for _, c := range champs {
		if d, ok := c.Defaut.(string); ok && c.ID == ChampConnexion {
			return d
		}
	}
	return ""
}

// ARelire dit si une lecture faite à lu est à relire à maintenant :
// jamais faite, ou de FraicheurLecture ou plus.
func ARelire(lu, maintenant time.Time) bool {
	return lu.IsZero() || maintenant.Sub(lu) >= FraicheurLecture
}

// Interface est une interface lue sur l'équipement (@interface).
type Interface struct {
	Nom, Etat, Mode, VLAN, PoE, Description string
}

// VLAN est un VLAN lu sur l'équipement (@vlan).
type VLAN struct {
	ID  int
	Nom string
}

func (i Interface) active() bool {
	return slices.Contains([]string{"up", "connected", "actif"}, strings.ToLower(i.Etat))
}

func (i Interface) acces() bool {
	return slices.Contains([]string{"access", "acces", "accès", "static access"}, strings.ToLower(i.Mode))
}

func (i Interface) trunk() bool { return strings.EqualFold(i.Mode, "trunk") }

func (i Interface) poe() bool {
	v := strings.ToLower(i.PoE)
	return v != "" && !slices.Contains([]string{"non", "no", "off", "0", "false", "n/a", "-", "never"}, v)
}

// Garde dit si l'interface passe le filtre ; un filtre inconnu ne garde
// rien.
func (i Interface) Garde(filtre string) bool {
	for _, f := range strings.Split(filtre, ",") {
		f = strings.ToLower(strings.TrimSpace(f))
		ok := true
		switch {
		case f == "":
		case f == "poe":
			ok = i.poe()
		case f == "acces" || f == "accès":
			ok = i.acces()
		case f == "trunk":
			ok = i.trunk()
		case f == "actifs":
			ok = i.active()
		case strings.HasPrefix(f, "vlan:"):
			ok = strings.TrimSpace(strings.TrimPrefix(f, "vlan:")) == strings.TrimSpace(i.VLAN)
		default:
			ok = false
		}
		if !ok {
			return false
		}
	}
	return true
}

// libelle joint les parties non vides par « · ».
func libelle(parties ...string) string {
	var l []string
	for _, p := range parties {
		if p = strings.TrimSpace(p); p != "" {
			l = append(l, p)
		}
	}
	return strings.Join(l, " · ")
}

// OptionsInterfaces rend les interfaces qui passent le filtre, avec leur
// description et leur état dans le libellé.
func OptionsInterfaces(l []Interface, filtre string) []Option {
	var o []Option
	for _, i := range l {
		if i.Nom != "" && i.Garde(filtre) {
			o = append(o, Option{Valeur: i.Nom, Libelle: libelle(i.Nom, i.Description, i.Etat)})
		}
	}
	return o
}

// OptionsVLANs rend les VLAN en options « id · nom ».
func OptionsVLANs(l []VLAN) []Option {
	var o []Option
	for _, v := range l {
		id := strconv.Itoa(v.ID)
		o = append(o, Option{Valeur: id, Libelle: libelle(id, v.Nom)})
	}
	return o
}

// DepuisLignes rend les interfaces et VLAN des lignes d'un inventaire, dans
// l'ordre ; un VLAN illisible ou déjà vu est ignoré.
func DepuisLignes(l []lignes.Ligne) ([]Interface, []VLAN) {
	var is []Interface
	var vs []VLAN
	for _, x := range l {
		c := x.Champs
		switch x.Type {
		case lignes.TypeInterface:
			if c["nom"] != "" {
				is = append(is, Interface{Nom: c["nom"], Etat: c["etat"], Mode: c["mode"], VLAN: c["vlan"], PoE: c["poe"], Description: c["description"]})
			}
		case lignes.TypeVLAN:
			id, err := strconv.Atoi(strings.TrimSpace(c["id"]))
			if err != nil || id < 1 || id > 4094 || slices.ContainsFunc(vs, func(v VLAN) bool { return v.ID == id }) {
				continue
			}
			vs = append(vs, VLAN{ID: id, Nom: c["nom"]})
		}
	}
	return is, vs
}
