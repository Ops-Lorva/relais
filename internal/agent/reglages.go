package agent

import (
	"encoding/json"
	"path/filepath"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// StockerReglages écrit les réglages reçus dans dossier/reglages.json
// (0600). Au jalon 1 ils sont stockés, pas appliqués.
func StockerReglages(dossier string, r agentproto.Reglages) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(dossier, "reglages.json"), append(b, '\n'))
}
