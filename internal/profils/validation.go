package profils

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// The rules are those of nm.Traduire, on the agent side: a profile
// accepted here is translated without error on the box. They are copied,
// the hub not importing internal/agent/nm (which pulls in
// internal/agent/systeme); TestValidationCroisee passes the same table of
// cases to both.

// ErrInvalide: the profile is refused.
var ErrInvalide = errors.New("profils: profil invalide")

// Limits of a profile (identical to the agent).
const (
	longueurNomMax = 48
	mtuMin, mtuMax = 576, 9000
	vlanMin        = 1
	vlanMax        = 4094
)

var nomInterface = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,14}$`)

var vitesses = []int{10, 100, 1000, 2500, 5000, 10000}

// erreur is a refusal, with its catalog key and its arguments.
type erreur struct {
	cle  string
	args []any
}

func (e erreur) Error() string               { return fmt.Sprintf("%v : %s %v", ErrInvalide, e.cle, e.args) }
func (e erreur) Is(cible error) bool         { return cible == ErrInvalide }
func invalide(cle string, args ...any) error { return erreur{cle: "profiles.error." + cle, args: args} }

// Message returns the refusal in ctx's language.
func Message(ctx context.Context, err error) string {
	var e erreur
	if errors.As(err, &e) {
		return i18n.TC(ctx, e.cle, e.args...)
	}
	return i18n.TC(ctx, "ui.error.internal")
}

// Valider checks a profile with the agent's rules.
func Valider(p agentproto.Profil) error {
	if err := validerNom(p.Nom); err != nil {
		return err
	}
	if len(p.Interfaces) == 0 {
		return invalide("no_interface")
	}
	var ifaces []string
	adressage := map[string][]string{} // interface → addresses
	modes := map[string]string{}
	for _, i := range p.Interfaces {
		if !nomInterface.MatchString(i.Nom) || strings.Contains(i.Nom, ".") {
			return invalide("interface", i.Nom)
		}
		if slices.Contains(ifaces, i.Nom) {
			return invalide("interface_twice", i.Nom)
		}
		if err := validerVitesse(i.Vitesse, i.Duplex); err != nil {
			return err
		}
		if err := validerAdressage(i.Nom, i.Mode, i.Adresses, i.MTU); err != nil {
			return err
		}
		ifaces = append(ifaces, i.Nom)
		adressage[i.Nom], modes[i.Nom] = i.Adresses, i.Mode
	}
	for _, v := range p.VLANs {
		if v.ID < vlanMin || v.ID > vlanMax {
			return invalide("vlan_range", v.ID)
		}
		if !slices.Contains(ifaces[:len(p.Interfaces)], v.Parent) {
			return invalide("vlan_parent", v.ID, v.Parent)
		}
		iface := v.Parent + "." + strconv.Itoa(v.ID)
		if slices.Contains(ifaces, iface) {
			return invalide("vlan_twice", v.ID, v.Parent)
		}
		if len(iface) > 15 {
			return invalide("interface", iface)
		}
		if err := validerAdressage(iface, v.Mode, v.Adresses, v.MTU); err != nil {
			return err
		}
		ifaces = append(ifaces, iface)
		adressage[iface], modes[iface] = v.Adresses, v.Mode
	}

	if g := p.Passerelle; g != nil {
		a, err := netip.ParseAddr(g.Adresse)
		if err != nil || !a.Is4() {
			return invalide("gateway", g.Adresse)
		}
		mode, connue := modes[g.Interface]
		switch {
		case !connue:
			return invalide("gateway_interface", g.Interface)
		case mode == "aucun":
			return invalide("gateway_no_address", g.Interface)
		case mode == "fixe" && !dansUnReseau(a, adressage[g.Interface]):
			return invalide("gateway_outside", a.String(), g.Interface)
		}
	}

	for _, r := range p.Routes {
		reseau, err := netip.ParsePrefix(r.Reseau)
		if err != nil || !reseau.Addr().Is4() {
			return invalide("route", r.Reseau)
		}
		via, err := netip.ParseAddr(r.Via)
		if err != nil || !via.Is4() {
			return invalide("route_via", r.Reseau, r.Via)
		}
		trouvee := false
		if r.Interface != "" {
			_, trouvee = modes[r.Interface]
		} else {
			trouvee = slices.ContainsFunc(ifaces, func(i string) bool { return dansUnReseau(via, adressage[i]) })
		}
		if !trouvee {
			return invalide("route_interface", r.Reseau)
		}
	}

	for _, d := range p.DNS {
		if a, err := netip.ParseAddr(d); err != nil || !a.Is4() {
			return invalide("dns", d)
		}
	}
	return nil
}

func validerNom(nom string) error {
	if nom == "" || strings.TrimSpace(nom) != nom || utf8.RuneCountInString(nom) > longueurNomMax || !utf8.ValidString(nom) {
		return invalide("name")
	}
	for _, r := range nom {
		if !unicode.IsPrint(r) {
			return invalide("name")
		}
	}
	return nil
}

func validerVitesse(vitesse int, duplex string) error {
	switch {
	case vitesse == 0 && duplex == "":
		return nil
	case !slices.Contains(vitesses, vitesse):
		return invalide("speed", vitesse)
	case duplex != "half" && duplex != "full":
		return invalide("duplex", vitesse)
	}
	return nil
}

func validerAdressage(iface, mode string, adresses []string, mtu int) error {
	switch mode {
	case "fixe":
		if len(adresses) == 0 {
			return invalide("static_no_address", iface)
		}
	case "dhcp": // secondary addresses allowed
	case "aucun":
		if len(adresses) > 0 {
			return invalide("none_with_address", iface)
		}
	default:
		return invalide("mode", iface)
	}
	vues := map[netip.Addr]bool{}
	for _, a := range adresses {
		p, err := netip.ParsePrefix(a)
		if err != nil || !p.Addr().Is4() || vues[p.Addr()] {
			return invalide("address", iface, a)
		}
		vues[p.Addr()] = true
	}
	if mtu != 0 && (mtu < mtuMin || mtu > mtuMax) {
		return invalide("mtu", iface, mtuMin, mtuMax)
	}
	return nil
}

func dansUnReseau(a netip.Addr, adresses []string) bool {
	for _, x := range adresses {
		if p, err := netip.ParsePrefix(x); err == nil && p.Masked().Contains(a) {
			return true
		}
	}
	return false
}
