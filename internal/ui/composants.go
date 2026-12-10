package ui

// Onglet is a sheet tab (onglets template). Compte, if it is not empty, is
// displayed as a badge.
type Onglet struct {
	Libelle, URL, Compte string
	On                   bool
}

// Puce is a filter chip with its count (puces template). Voyant: "ok",
// "off", "warn" or "" (without an indicator).
type Puce struct {
	Libelle, URL string
	Compte       int
	Voyant       string
	On           bool
}

// Formulaire is a settings form (formulaire-reglages template): labels on
// the left, fields on the right, buttons below. Elevation sets
// data-elevation (action under elevation).
type Formulaire struct {
	Action    string
	Elevation bool
	Champs    []Champ
	Boutons   []Bouton
}

// Champ is a field of Formulaire. Type: text (default), password, email,
// select, textarea, case (value checked if Coche) or groupe (subheading,
// only Libelle counts). Court: narrow field (port, duration).
type Champ struct {
	Libelle, Nom, Type, Valeur, Indice string
	Court, Coche, Requis               bool
	Options                            []Option
}

// Option is a choice of a select Champ.
type Option struct {
	Valeur, Libelle string
	Choisi          bool
}

// Bouton is a submit button of Formulaire; Nom and Valeur, if set, say
// which one was pressed.
type Bouton struct {
	Libelle, Nom, Valeur string
	Principal, Attention bool
}
