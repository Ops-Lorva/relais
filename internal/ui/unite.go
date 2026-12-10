package ui

import "net/http"

// CompteBoitiers is the counter displayed in the rail: boxes visible to
// the user, online and offline.
type CompteBoitiers struct {
	EnLigne, HorsLigne int
}

// CompterBoitiers returns the counter of the request's user; plugged in
// at startup to boitiers.Compteur. nil = no counter.
var CompterBoitiers func(r *http.Request) CompteBoitiers
