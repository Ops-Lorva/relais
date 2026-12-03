package main

import (
	"sync"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// appliqueur applique les réglages du hub un à la fois. Reçus pendant une
// application, ils ne sont pas mis en file : seul le dernier est appliqué
// ensuite, les précédents sont déjà dépassés.
type appliqueur struct {
	appliquer func(agentproto.Reglages)

	mu      sync.Mutex
	dernier *agentproto.Reglages // en attente
	enCours bool
}

func nouvelAppliqueur(f func(agentproto.Reglages)) *appliqueur {
	return &appliqueur{appliquer: f}
}

// soumettre demande l'application de r sans attendre.
func (a *appliqueur) soumettre(r agentproto.Reglages) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dernier = &r
	if !a.enCours {
		a.enCours = true
		go a.boucle()
	}
}

func (a *appliqueur) boucle() {
	for {
		a.mu.Lock()
		r := a.dernier
		a.dernier = nil
		if r == nil {
			a.enCours = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
		a.appliquer(*r)
	}
}
