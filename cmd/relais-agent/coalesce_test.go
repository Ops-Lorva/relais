package main

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestReglagesCoalesces : une seule application à la fin ; reçus pendant
// qu'elle tourne, les réglages ne sont pas mis en file : seul le dernier
// est appliqué ensuite.
func TestReglagesCoalesces(t *testing.T) {
	var mu sync.Mutex
	var appliquees []int64
	enCours, maxEnCours := 0, 0
	premier := make(chan struct{})
	liberer := make(chan struct{})
	fini := make(chan struct{}, 4)
	c := nouvelAppliqueur(func(r agentproto.Reglages) {
		mu.Lock()
		enCours++
		maxEnCours = max(maxEnCours, enCours)
		n := len(appliquees)
		appliquees = append(appliquees, r.Version)
		mu.Unlock()
		if n == 0 {
			close(premier)
			<-liberer
		}
		mu.Lock()
		enCours--
		mu.Unlock()
		fini <- struct{}{}
	})
	c.soumettre(agentproto.Reglages{Version: 1})
	<-premier
	c.soumettre(agentproto.Reglages{Version: 2})
	c.soumettre(agentproto.Reglages{Version: 3})
	close(liberer)
	for range 2 {
		select {
		case <-fini:
		case <-time.After(5 * time.Second):
			t.Fatal("application non terminée")
		}
	}
	select {
	case <-fini:
		t.Fatal("application en trop")
	case <-time.After(50 * time.Millisecond):
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(appliquees, []int64{1, 3}) || maxEnCours != 1 {
		t.Fatalf("appliquées %v, au plus %d à la fois", appliquees, maxEnCours)
	}
}
