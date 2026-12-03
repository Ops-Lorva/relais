package agent

import (
	"encoding/json"
	"errors"
	"os"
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

// LireReglages relit dossier/reglages.json ; sans fichier, des réglages
// de version 0 (aucun réglage du hub).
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
