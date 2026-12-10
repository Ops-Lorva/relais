package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// StockerReglages writes the settings received into dossier/reglages.json
// (0600). At milestone 1 they are stored, not applied.
func StockerReglages(dossier string, r agentproto.Reglages) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(dossier, "reglages.json"), append(b, '\n'))
}

// LireReglages rereads dossier/reglages.json; without a file, settings of
// version 0 (no hub settings).
func LireReglages(dossier string) (agentproto.Reglages, error) {
	var r agentproto.Reglages
	b, err := agentclient.LireFichier(filepath.Join(dossier, "reglages.json"))
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}
