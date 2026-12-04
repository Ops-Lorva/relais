// Package formulaire construit le formulaire de lancement d'un script à
// partir de son relais.yaml (types du §7.1 bis, visible_si, sources) et
// valide les valeurs saisies. Paquet pur, partagé par le hub (lancement
// depuis la fiche) et l'agent (page web locale, menu SSH) : il importe
// internal/manifeste, jamais internal/scripts ni rien du hub.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 2. D'ici là,
// Construire ne rend aucun champ et Valider refuse tout.
package formulaire

import "github.com/Ops-Lorva/relais/internal/manifeste"

// Champs ajoutés au formulaire hors du manifeste : la connexion à
// l'équipement (si besoin contient equipement ou console) et la
// destination des fichiers déposés (« Ranger le résultat dans »). Leurs
// valeurs validées sont rendues sous ces clés.
const (
	ChampConnexion   = "_connexion"
	ChampDestination = "_destination"
)

// Clé d'erreur (i18n) rendue par le bouchon.
const ErreurNonImplemente = "form.error.not_implemented"

// Champ est un champ du formulaire, prêt à rendre (HTML ou texte).
type Champ struct {
	ID, Type, Libelle, Aide, Source, Filtre, Dossier string
	Requis, Multiple                                 bool
	Defaut                                           any
	Options                                          []Option
	Min, Max                                         *float64
	Motif                                            string
	VisibleSi                                        *Condition
}

// Option est un choix d'une liste ; Groupe regroupe à l'affichage
// (« Ports », « Hôtes du dernier scan »…).
type Option struct {
	Valeur, Libelle, Groupe string
}

// Condition est un visible_si : Champ Operateur Valeur, Operateur "==" ou
// "!=" ; Valeur vide avec "==" : case cochée.
type Condition struct {
	Champ, Operateur, Valeur string
}

// Contexte porte les listes connues de l'appelant. Destinations : choix
// de « Ranger le résultat dans » (valeurs agentproto.LireDestination),
// DestinationDefaut la valeur cochée ; aucune destination : pas de champ.
type Contexte struct {
	Ports, Connexions, Fichiers, Identifiants []Option
	Listes                                    map[string][]Option // source: script, par id de champ
	Destinations                              []Option
	DestinationDefaut                         string
	ModeTechnicien                            bool
}

// Construire rend les champs du formulaire de m dans le contexte c.
func Construire(m manifeste.Manifeste, c Contexte) []Champ { return nil }

// Valider contrôle valeurs (formulaire posté) et rend les valeurs à
// transmettre (champs masqués exclus, mot_de_passe compris : à mettre
// dans Secrets par l'appelant) et les erreurs par champ (clés i18n).
func Valider(champs []Champ, valeurs map[string][]string) (map[string]string, map[string]string) {
	return nil, map[string]string{"": ErreurNonImplemente}
}
