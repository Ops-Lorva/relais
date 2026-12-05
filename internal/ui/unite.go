package ui

import "net/http"

// Parc est le compteur du parc affiché dans le rail : boîtiers visibles
// par l'utilisateur, en ligne et hors ligne.
type Parc struct {
	EnLigne, HorsLigne int
}

// Baie rend le compteur du parc de l'utilisateur de la requête ; branchée
// au démarrage sur boitiers.Baie. nil = pas de compteur.
var Baie func(r *http.Request) Parc
