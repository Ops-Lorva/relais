package ui

import "net/http"

// CompteBoitiers est le compteur affiché dans le rail : boîtiers
// visibles par l'utilisateur, en ligne et hors ligne.
type CompteBoitiers struct {
	EnLigne, HorsLigne int
}

// CompterBoitiers rend le compteur de l'utilisateur de la requête ;
// branchée au démarrage sur boitiers.Compteur. nil = pas de compteur.
var CompterBoitiers func(r *http.Request) CompteBoitiers
