// Package formulaire builds a script's launch form from its relais.yaml
// (types of §7.1 bis, visible_si, sources) and validates the entered
// values. Pure package, shared by the hub (launch from the sheet) and the
// agent (local web page, SSH menu): it imports internal/manifeste, never
// internal/scripts nor anything from the hub.
package formulaire

import "time"

// Fields added to the form outside the manifest: the connection to the
// device (if besoin contains equipement or console) and the destination
// of the dropped files ("Ranger le résultat dans"). Their validated
// values are returned under these keys.
const (
	ChampConnexion   = "_connexion"
	ChampDestination = "_destination"
)

// Types of the fields added outside the manifest.
const (
	TypeConnexion   = "connexion"
	TypeDestination = "destination"
)

// Champ is a field of the form, ready to render (HTML or text).
type Champ struct {
	ID, Type, Libelle, Aide, Source, Filtre, Dossier string
	Requis, Multiple                                 bool
	Defaut                                           any
	Options                                          []Option
	Min, Max                                         *float64
	Motif                                            string
	VisibleSi                                        *Condition
	// Libre: free entry allowed outside the Options (technician mode for a
	// list read on the device; new address for the connection).
	Libre bool
	// Manuel (credential): the credential can also be entered by hand, the
	// only way to an undeclared connection except for the admin.
	Manuel bool
	// Declarees (connection): values declared on the box, to which a vault
	// credential can go; CoffrePartout (connection, or credential of a script
	// without a connection):
	// to any connection (admin).
	Declarees     []string
	CoffrePartout bool
	// LuLe (source interfaces, vlans): time of the read on the device, zero
	// if never read; Relire: read missing or FraicheurLecture old or more,
	// the form offers "Relire".
	LuLe   time.Time
	Relire bool
}

// Option is a choice of a list; Groupe groups on display ("Ports",
// "Hôtes du dernier scan"…). SansDefaut: never offered by default, it is
// chosen (global credential, red team J6).
type Option struct {
	Valeur, Libelle, Groupe string
	SansDefaut              bool
}

// Condition is a visible_si: Champ Operateur Valeur, Operateur "==" or
// "!="; empty Valeur with "==": box checked.
type Condition struct {
	Champ, Operateur, Valeur string
}

// Contexte carries the caller's known lists. Ports: value = port name
// (console1); Connexions: devices reachable over the network, value
// "ssh:<adresse>" or "telnet:<adresse>" (the ports are added by
// Construire, value "console:<port>"); Identifiants: the most specific
// first (identifiants.Choisir), the first that is not SansDefaut is
// offered. Destinations: choices
// of "Ranger le résultat dans" (agentproto.LireDestination values),
// DestinationDefaut the checked value; no destination: no field.
type Contexte struct {
	Ports, Connexions, Fichiers, Identifiants []Option
	Listes                                    map[string][]Option // source: script, by field id
	Destinations                              []Option
	DestinationDefaut                         string
	ModeTechnicien                            bool
	// Declarees: values of Connexions declared on the box (devices of its
	// inventory); the ports always are. Outside CoffrePartout (admin), a
	// vault credential only goes to them: to an entered or merely offered
	// address (scan, recent), it is entered by hand.
	Declarees     []string
	CoffrePartout bool
	// Lectures: time of the read on the device of the lists of the
	// interfaces or vlans source fields, by field id (absent: never read);
	// Maintenant: the reference time (zero: time.Now).
	Lectures   map[string]time.Time
	Maintenant time.Time
	// InterfacesBoitier: the box's network interfaces (OptionInterface),
	// offered to the "box interface" parameters; nil when they are not known
	// (box offline, agent that does not report them): these parameters stay
	// a free entry.
	InterfacesBoitier []Option
}
