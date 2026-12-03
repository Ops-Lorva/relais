// Package acces ferme les terminaux et les rebonds SSH d'un utilisateur
// qui perd l'accès à un boîtier : boîtier déplacé, droits retirés, compte
// désactivé, clé SSH retirée. Il écoute le bus d'événements et appelle
// chaque Fermeur enregistré (console et shell, rebond SSH).
package acces

import (
	"context"
	"sync"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Fermeur ferme ce qu'un utilisateur a d'ouvert sur des boîtiers.
type Fermeur interface {
	// FermerUtilisateur ferme les terminaux ou rebonds de l'utilisateur
	// vers les boîtiers pour lesquels garder rend faux, et rend le nombre
	// de fermetures.
	FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int
}

var (
	mu    sync.Mutex
	liste []Fermeur
)

// Enregistrer ajoute f aux Fermeurs appelés à chaque perte d'accès.
func Enregistrer(f Fermeur) {
	mu.Lock()
	defer mu.Unlock()
	liste = append(liste, f)
}

// fermeurs rend une copie des Fermeurs enregistrés.
func fermeurs() []Fermeur {
	mu.Lock()
	defer mu.Unlock()
	return append([]Fermeur(nil), liste...)
}

// Demarrer abonne le paquet au bus d'événements de d, jusqu'à la fin de
// ctx. Bouchon jusqu'à la tâche 4 du jalon 4 : rien n'est fermé.
func Demarrer(ctx context.Context, d *app.Deps) {}
