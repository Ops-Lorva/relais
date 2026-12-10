package formulaire

import (
	"fmt"
	"slices"
	"time"

	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// Prefix of the value of a connection through a console port.
const prefixeConsole = "console:"

// Construire returns the fields of m's form in context c: the manifest's
// parameters in order, then the connection (if besoin contains equipement
// or console; first if a list is read on the device it designates) and
// the destination (if m.Depose and a destination is known).
func Construire(m manifeste.Manifeste, c Contexte) []Champ {
	var champs []Champ
	for _, p := range m.Parametres {
		champs = append(champs, champDe(p, c))
	}
	if cx, ok := connexion(m.Besoin, c); ok {
		// To a free address, the credential can also be entered by hand.
		for i := range champs {
			champs[i].Manuel = champs[i].Type == "identifiant" && cx.Libre
		}
		if LuesSurEquipement(m) {
			champs = append([]Champ{cx}, champs...)
		} else {
			champs = append(champs, cx)
		}
	} else {
		// Without a connection, the script chooses alone where to send the
		// credential: except for the admin, it is entered by hand (red team J5).
		for i := range champs {
			if champs[i].Type == "identifiant" {
				champs[i].Manuel, champs[i].CoffrePartout = true, c.CoffrePartout
			}
		}
	}
	if m.Depose && len(c.Destinations) > 0 {
		champs = append(champs, Champ{ID: ChampDestination, Type: TypeDestination, Requis: true,
			Options: c.Destinations, Defaut: defautDestination(c)})
	}
	return champs
}

// champDe translates a manifest parameter.
func champDe(p manifeste.Parametre, c Contexte) Champ {
	ch := Champ{ID: p.ID, Type: p.Type, Libelle: p.Libelle, Aide: p.Aide, Source: p.Source, Filtre: p.Filtre,
		Dossier: p.Dossier, Requis: p.Requis, Multiple: p.Multiple, Defaut: p.Defaut, Min: p.Min, Max: p.Max,
		Motif: p.Motif, VisibleSi: lireCondition(p.VisibleSi)}
	if ch.Libelle == "" {
		ch.Libelle = p.ID
	}
	switch {
	case p.Source != "":
		ch.Options = c.Listes[p.ID]
		ch.Libre = c.ModeTechnicien
		if LueSurEquipement(p.Source) {
			now := c.Maintenant
			if now.IsZero() {
				now = time.Now()
			}
			ch.LuLe = c.Lectures[p.ID]
			ch.Relire = ARelire(ch.LuLe, now)
		}
	case p.InterfaceDuBoitier() && c.InterfacesBoitier != nil:
		ch.Source, ch.Options = SourceBoitier, c.InterfacesBoitier
	case p.Type == "choix":
		for _, o := range p.Options {
			ch.Options = append(ch.Options, Option{Valeur: o, Libelle: o})
		}
	case p.Type == "identifiant":
		ch.Options = c.Identifiants
		if i := slices.IndexFunc(ch.Options, func(o Option) bool { return !o.SansDefaut }); ch.Defaut == nil && i >= 0 {
			ch.Defaut = ch.Options[i].Valeur
		}
	case p.Type == "fichier":
		ch.Options = c.Fichiers
	case p.Type == "port_console":
		ch.Options = c.Ports
		if len(ch.Options) == 1 {
			ch.Defaut = ch.Options[0].Valeur
		}
	case p.Type == "mot_de_passe":
		ch.Defaut = nil // never from a manifest to a screen
	}
	if ch.Defaut != nil {
		if _, ok := ch.Defaut.(bool); !ok {
			ch.Defaut = fmt.Sprint(ch.Defaut)
		}
	}
	return ch
}

// connexion returns the "Connexion" field according to besoin: equipement
// → ports and addresses (new address allowed); console → ports only.
func connexion(besoin []string, c Contexte) (Champ, bool) {
	equipement := slices.Contains(besoin, "equipement")
	if !equipement && !slices.Contains(besoin, "console") {
		return Champ{}, false
	}
	ch := Champ{ID: ChampConnexion, Type: TypeConnexion, Requis: true, Libre: equipement, CoffrePartout: c.CoffrePartout}
	for _, p := range c.Ports {
		p.Valeur = prefixeConsole + p.Valeur
		ch.Options = append(ch.Options, p)
		ch.Declarees = append(ch.Declarees, p.Valeur)
	}
	if equipement {
		ch.Options = append(ch.Options, c.Connexions...)
		for _, o := range c.Connexions {
			if slices.Contains(c.Declarees, o.Valeur) {
				ch.Declarees = append(ch.Declarees, o.Valeur)
			}
		}
	}
	if len(ch.Options) == 1 {
		ch.Defaut = ch.Options[0].Valeur
	}
	return ch, true
}

// defautDestination returns c.DestinationDefaut if it is offered,
// otherwise the first destination.
func defautDestination(c Contexte) string {
	for _, o := range c.Destinations {
		if o.Valeur == c.DestinationDefaut {
			return o.Valeur
		}
	}
	return c.Destinations[0].Valeur
}
