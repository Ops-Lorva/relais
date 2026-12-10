package passerelle

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestOrdreMessagesExecution: a box sends the last output lines of an
// execution, then its end, one behind the other. The hub must handle the
// output before the end: after the end, executions.recevoirSortie ignores
// the lines (e.fini). A slow hook on the output is enough to reveal a
// parallel dispatch (one goroutine per message).
func TestOrdreMessagesExecution(t *testing.T) {
	h := hubAgents(t)
	_, jeton := h.boitier(t, "Relais-06")
	var mu sync.Mutex
	var ordre []string
	noter := func(s string) {
		mu.Lock()
		ordre = append(ordre, s)
		mu.Unlock()
	}
	h.p.SurMessage(agentproto.TExecutionSortie, func(int64, agentproto.Message) {
		time.Sleep(150 * time.Millisecond)
		noter("sortie")
	})
	h.p.SurMessage(agentproto.TExecutionFin, func(int64, agentproto.Message) { noter("fin") })
	a := h.connecter(t, jeton)
	a.saluer()
	a.envoyer(agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: "h-0123456789abcdef", Lignes: []string{"dernière ligne"}})
	a.envoyer(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: "h-0123456789abcdef", Code: 0})
	sousPeu(t, "sortie et fin traitées", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(ordre) == 2
	})
	mu.Lock()
	defer mu.Unlock()
	if ordre[0] != "sortie" || ordre[1] != "fin" {
		t.Fatalf("ordre de traitement %v : la fin passe avant la dernière sortie, qui est perdue", ordre)
	}
}

// TestOrdreMessagesApresDeconnexion: the messages received just before
// the disconnection are still handled, in order.
func TestOrdreMessagesApresDeconnexion(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	var mu sync.Mutex
	var ordre []string
	noter := func(s string) {
		mu.Lock()
		ordre = append(ordre, s)
		mu.Unlock()
	}
	h.p.SurMessage(agentproto.TExecutionEtat, func(int64, agentproto.Message) {
		time.Sleep(100 * time.Millisecond)
		noter("etape")
	})
	h.p.SurMessage(agentproto.TExecutionSortie, func(int64, agentproto.Message) {
		time.Sleep(100 * time.Millisecond)
		noter("sortie")
	})
	h.p.SurMessage(agentproto.TExecutionFin, func(int64, agentproto.Message) { noter("fin") })
	a := h.connecter(t, jeton)
	a.saluer()
	a.envoyer(agentproto.TExecutionEtat, agentproto.ExecutionEtat{ID: "h-0123456789abcdef", Etape: 1, Statut: "ok"})
	a.envoyer(agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: "h-0123456789abcdef", Lignes: []string{"r-deux"}})
	a.envoyer(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: "h-0123456789abcdef", Code: 0})
	a.c.Close(websocket.StatusNormalClosure, "")
	sousPeu(t, "boîtier hors ligne", func() bool { return !h.p.EnLigne(id) })
	sousPeu(t, "messages traités après la déconnexion", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(ordre) == 3
	})
	mu.Lock()
	defer mu.Unlock()
	if ordre[0] != "etape" || ordre[1] != "sortie" || ordre[2] != "fin" {
		t.Fatalf("ordre de traitement %v", ordre)
	}
}

// TestFileMessagesPleine: a blocked hook does not block the read; when
// the box's queue overflows, the hub cuts the connection rather than
// losing a message silently.
func TestFileMessagesPleine(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	bloque := make(chan struct{})
	defer close(bloque)
	h.p.SurMessage(agentproto.TExecutionSortie, func(int64, agentproto.Message) { <-bloque })
	a := h.connecter(t, jeton)
	a.saluer()
	m, _ := agentproto.Nouveau(agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: "h-0123456789abcdef", Lignes: []string{"x"}})
	b, _ := json.Marshal(m)
	go func() {
		for range fileMessagesMax + 10 {
			if a.c.Write(context.Background(), websocket.MessageText, b) != nil {
				return
			}
		}
	}()
	for {
		if _, _, err := a.lire(); err != nil {
			if s := websocket.CloseStatus(err); s != websocket.StatusTryAgainLater {
				t.Fatalf("fermeture %v (%v), StatusTryAgainLater attendu", s, err)
			}
			break
		}
	}
	sousPeu(t, "boîtier hors ligne", func() bool { return !h.p.EnLigne(id) })
}
