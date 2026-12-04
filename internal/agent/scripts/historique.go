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

// Historique local, dans l'état de l'agent : les dernières exécutions,
// sans secret (paramètres sans secret, lignes masquées).
const (
	fichierHistorique = "scripts-historique.json"
	maxHistorique     = 50
	lignesHistorique  = 200
)

type historique struct {
	chemin string
	mu     sync.Mutex
	l      []agentproto.ExecutionLocale // de la plus ancienne à la plus récente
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

// ajouter garde e, et seulement les maxHistorique dernières.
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

// liste rend l'historique, de la plus récente à la plus ancienne.
func (h *historique) liste() []agentproto.ExecutionLocale {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := make([]agentproto.ExecutionLocale, 0, len(h.l))
	for i := len(h.l) - 1; i >= 0; i-- {
		r = append(r, h.l[i])
	}
	return r
}
