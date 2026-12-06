// Package formulaire construit le formulaire de lancement d'un script à
// partir de son relais.yaml (types du §7.1 bis, visible_si, sources) et
// valide les valeurs saisies. Paquet pur, partagé par le hub (lancement
// depuis la fiche) et l'agent (page web locale, menu SSH) : il importe
// internal/manifeste, jamais internal/scripts ni rien du hub.
package formulaire

import "time"

// Champs ajoutés au formulaire hors du manifeste : la connexion à
// l'équipement (si besoin contient equipement ou console) et la
// destination des fichiers déposés (« Ranger le résultat dans »). Leurs
// valeurs validées sont rendues sous ces clés.
const (
	ChampConnexion   = "_connexion"
	ChampDestination = "_destination"
)

// Types des champs ajoutés hors du manifeste.
const (
	TypeConnexion   = "connexion"
	TypeDestination = "destination"
)

// Champ est un champ du formulaire, prêt à rendre (HTML ou texte).
type Champ struct {
	ID, Type, Libelle, Aide, Source, Filtre, Dossier string
	Requis, Multiple                                 bool
	Defaut                                           any
	Options                                          []Option
	Min, Max                                         *float64
	Motif                                            string
	VisibleSi                                        *Condition
	// Libre : saisie libre permise hors des Options (mode technicien pour
	// une liste lue sur l'équipement ; adresse nouvelle pour la connexion).
	Libre bool
	// Manuel (identifiant) : l'identifiant peut aussi se saisir à la main,
	// seule voie vers une connexion non déclarée hors admin.
	Manuel bool
	// Declarees (connexion) : valeurs déclarées sur le boîtier, vers
	// lesquelles un identifiant du coffre peut partir ; CoffrePartout
	// (connexion, ou identifiant d'un script sans connexion) :
	// vers toute connexion (admin).
	Declarees     []string
	CoffrePartout bool
	// LuLe (source interfaces, vlans) : heure de la lecture sur
	// l'équipement, zéro si jamais lu ; Relire : lecture absente ou de
	// FraicheurLecture ou plus, le formulaire propose « Relire ».
	LuLe   time.Time
	Relire bool
}

// Option est un choix d'une liste ; Groupe regroupe à l'affichage
// (« Ports », « Hôtes du dernier scan »…). SansDefaut : jamais proposée
// par défaut, elle se choisit (identifiant global, red team J6).
type Option struct {
	Valeur, Libelle, Groupe string
	SansDefaut              bool
}

// Condition est un visible_si : Champ Operateur Valeur, Operateur "==" ou
// "!=" ; Valeur vide avec "==" : case cochée.
type Condition struct {
	Champ, Operateur, Valeur string
}

// Contexte porte les listes connues de l'appelant. Ports : valeur = nom
// du port (console1) ; Connexions : équipements joignables par le réseau,
// valeur "ssh:<adresse>" ou "telnet:<adresse>" (les ports y sont ajoutés
// par Construire, valeur "console:<port>") ; Identifiants : le plus précis
// d'abord (identifiants.Choisir), le premier qui n'est pas SansDefaut est
// proposé. Destinations : choix
// de « Ranger le résultat dans » (valeurs agentproto.LireDestination),
// DestinationDefaut la valeur cochée ; aucune destination : pas de champ.
type Contexte struct {
	Ports, Connexions, Fichiers, Identifiants []Option
	Listes                                    map[string][]Option // source: script, par id de champ
	Destinations                              []Option
	DestinationDefaut                         string
	ModeTechnicien                            bool
	// Declarees : valeurs de Connexions déclarées sur le boîtier
	// (équipements de son inventaire) ; les ports le sont toujours. Hors
	// CoffrePartout (admin), un identifiant du coffre ne part que vers
	// elles : vers une adresse saisie ou seulement proposée (scan,
	// récentes), il se saisit à la main.
	Declarees     []string
	CoffrePartout bool
	// Lectures : heure de la lecture sur l'équipement des listes des
	// champs source interfaces ou vlans, par id de champ (absente : jamais
	// lue) ; Maintenant : l'heure de référence (zéro : time.Now).
	Lectures   map[string]time.Time
	Maintenant time.Time
	// InterfacesBoitier : interfaces réseau du boîtier (OptionInterface),
	// proposées aux paramètres « interface du boîtier » ; nil quand elles
	// ne sont pas connues (boîtier hors ligne, agent qui ne les remonte
	// pas) : ces paramètres restent une saisie libre.
	InterfacesBoitier []Option
}
