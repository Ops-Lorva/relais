package ui

// Onglet est un onglet de fiche (gabarit onglets). Compte, s'il n'est pas
// vide, s'affiche en pastille.
type Onglet struct {
	Libelle, URL, Compte string
	On                   bool
}

// Puce est une puce de filtre avec son compte (gabarit puces). Voyant :
// "ok", "off", "warn" ou "" (sans voyant).
type Puce struct {
	Libelle, URL string
	Compte       int
	Voyant       string
	On           bool
}

// Formulaire est un formulaire de réglages (gabarit formulaire-reglages) :
// libellés à gauche, champs à droite, boutons dessous. Elevation pose
// data-elevation (action sous élévation).
type Formulaire struct {
	Action    string
	Elevation bool
	Champs    []Champ
	Boutons   []Bouton
}

// Champ est un champ de Formulaire. Type : text (défaut), password,
// email, select, textarea, case (valeur cochée si Coche) ou groupe
// (intertitre, seul Libelle compte). Court : champ étroit (port, durée).
type Champ struct {
	Libelle, Nom, Type, Valeur, Indice string
	Court, Coche, Requis               bool
	Options                            []Option
}

// Option est un choix d'un Champ select.
type Option struct {
	Valeur, Libelle string
	Choisi          bool
}

// Bouton est un bouton d'envoi de Formulaire ; Nom et Valeur, s'ils sont
// posés, disent lequel a été pressé.
type Bouton struct {
	Libelle, Nom, Valeur string
	Principal, Attention bool
}
