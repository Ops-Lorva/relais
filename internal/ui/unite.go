package ui

import "net/http"

// Unite est un boîtier tel que dessiné dans la baie à gauche des pages.
type Unite struct {
	ID        int64
	Nom       string
	Sous      string   // ligne sous le nom : site, modèle…
	Ports     []string // par port console : "repond" | "muet" | "absent"
	Presence  string   // "ok" | "off"
	Selection bool     // boîtier de la page courante
}

// Baie rend les unités visibles par l'utilisateur de la requête ;
// branchée au démarrage sur boitiers.Baie. nil = baie vide.
var Baie func(r *http.Request) []Unite
