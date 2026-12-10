package main

import (
	"sync"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// appliqueur applies the hub settings one at a time. Settings received
// during an application are not queued: only the last one is applied
// afterwards, the previous ones are already outdated.
type appliqueur struct {
	appliquer func(agentproto.Reglages)

	mu      sync.Mutex
	dernier *agentproto.Reglages // pending
	enCours bool
}

func nouvelAppliqueur(f func(agentproto.Reglages)) *appliqueur {
	return &appliqueur{appliquer: f}
}

// soumettre requests the application of r without waiting.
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
