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

// TestOrdreMessagesExecution : un boîtier envoie les dernières lignes de
// sortie d'une exécution, puis sa fin, l'un derrière l'autre. Le hub doit
// traiter la sortie avant la fin : après la fin, executions.recevoirSortie
// ignore les lignes (e.fini). Un crochet lent sur la sortie suffit à
// révéler un dispatch en parallèle (une goroutine par message).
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

// TestOrdreMessagesApresDeconnexion : les messages reçus juste avant la
// déconnexion sont encore traités, dans l'ordre.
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

// TestFileMessagesPleine : un crochet bloqué ne bloque pas la lecture ;
// quand la file du boîtier déborde, le hub coupe la connexion plutôt que
// de perdre un message en silence.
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
