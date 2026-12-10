package formulaire

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// Lists read on the device (§7.1 bis): source: interfaces (filters poe,
// acces, trunk, actifs, "vlan: N", combinable by comma) and source:
// vlans. The hub keeps them in memory per connection, for the duration of
// a read (executions, 0.7 redesign); the box, from the last local
// inventory execution per connection.
const (
	SourceInterfaces = "interfaces"
	SourceVLANs      = "vlans"
)

// SourceBoitier is the source set on the field of a "box interface"
// parameter (manifest, boitier: true) when the box's interfaces are
// known: the field becomes a list, validated against them.
const SourceBoitier = "boitier"

// OptionInterface returns the option of a box interface: its name, and
// its addresses after it ("eth0 — 192.168.1.20/24").
func OptionInterface(nom string, adresses []string) Option {
	o := Option{Valeur: nom, Libelle: nom}
	if len(adresses) > 0 {
		o.Libelle += " — " + strings.Join(adresses, ", ")
	}
	return o
}

// FraicheurLecture: beyond it, or without a read, the form offers
// "Relire".
const FraicheurLecture = 15 * time.Minute

// LueSurEquipement says whether the source is read on the device.
func LueSurEquipement(source string) bool {
	return source == SourceInterfaces || source == SourceVLANs
}

// LuesSurEquipement says whether m has a field read on the device: its
// form then asks for the connection first.
func LuesSurEquipement(m manifeste.Manifeste) bool {
	return slices.ContainsFunc(m.Parametres, func(p manifeste.Parametre) bool { return LueSurEquipement(p.Source) })
}

// ConnexionChoisie returns the connection whose lists to read: the
// requested one, otherwise the one offered by default (the only one in
// the list); "": none.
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

// ARelire says whether a read done at lu is to be redone at maintenant:
// never done, or FraicheurLecture old or more.
func ARelire(lu, maintenant time.Time) bool {
	return lu.IsZero() || maintenant.Sub(lu) >= FraicheurLecture
}

// Interface is an interface read on the device (@interface).
type Interface struct {
	Nom, Etat, Mode, VLAN, PoE, Description string
}

// VLAN is a VLAN read on the device (@vlan).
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

// Garde says whether the interface passes the filter; an unknown filter
// keeps nothing.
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

// libelle joins the non-empty parts with "·".
func libelle(parties ...string) string {
	var l []string
	for _, p := range parties {
		if p = strings.TrimSpace(p); p != "" {
			l = append(l, p)
		}
	}
	return strings.Join(l, " · ")
}

// OptionsInterfaces returns the interfaces that pass the filter, with
// their description and their state in the label.
func OptionsInterfaces(l []Interface, filtre string) []Option {
	var o []Option
	for _, i := range l {
		if i.Nom != "" && i.Garde(filtre) {
			o = append(o, Option{Valeur: i.Nom, Libelle: libelle(i.Nom, i.Description, i.Etat)})
		}
	}
	return o
}

// OptionsVLANs returns the VLANs as "id · nom" options.
func OptionsVLANs(l []VLAN) []Option {
	var o []Option
	for _, v := range l {
		id := strconv.Itoa(v.ID)
		o = append(o, Option{Valeur: id, Libelle: libelle(id, v.Nom)})
	}
	return o
}

// DepuisLignes returns the interfaces and VLANs of an inventory's lines,
// in order; an unreadable or already-seen VLAN is ignored.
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
