package scripts

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Local history, in the agent's state: the last executions, without
// secrets (parameters without secrets, masked lines).
const (
	fichierHistorique = "scripts-historique.json"
	maxHistorique     = 50
	lignesHistorique  = 200
)

type historique struct {
	chemin string
	mu     sync.Mutex
	l      []agentproto.ExecutionLocale // from the oldest to the most recent
}

func chargerHistorique(dossier string) (*historique, error) {
	h := &historique{chemin: filepath.Join(dossier, fichierHistorique)}
	b, err := agentclient.LireFichier(h.chemin)
	if errors.Is(err, fs.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &h.l); err != nil {
		return nil, err
	}
	return h, nil
}

// ajouter keeps e, and only the last maxHistorique.
func (h *historique) ajouter(e agentproto.ExecutionLocale) error {
	if len(e.Lignes) > lignesHistorique {
		e.Lignes = e.Lignes[len(e.Lignes)-lignesHistorique:]
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.l = append(h.l, e)
	if len(h.l) > maxHistorique {
		h.l = append([]agentproto.ExecutionLocale(nil), h.l[len(h.l)-maxHistorique:]...)
	}
	b, err := json.Marshal(h.l)
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(h.chemin, b)
}

// liste returns the history, from the most recent to the oldest.
func (h *historique) liste() []agentproto.ExecutionLocale {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := make([]agentproto.ExecutionLocale, 0, len(h.l))
	for i := len(h.l) - 1; i >= 0; i-- {
		r = append(r, h.l[i])
	}
	return r
}
