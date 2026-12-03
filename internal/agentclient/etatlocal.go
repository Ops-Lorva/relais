package agentclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// EtatLocal est ce que le boîtier garde de son appairage, dans agent.json.
type EtatLocal struct {
	BoitierID   int64             `json:"boitier_id"`
	Nom         string            `json:"nom"`
	URLAgent    string            `json:"url_agent"` // URL rendue à l'appairage
	Jeton       string            `json:"jeton"`
	CleWGPrivee string            `json:"cle_wg_privee"`
	Ports       map[string]string `json:"ports"` // clé stable du port → "consoleN"
	// Tunnel est la dernière configuration de tunnel reçue ; nil sans tunnel.
	Tunnel *agentproto.Tunnel `json:"tunnel,omitempty"`
	// URLSecours est l'URL publique du hub, si le tunnel ne passe pas ;
	// vide pour un boîtier appairé au jalon 1 (URLAgent en tient lieu).
	URLSecours string `json:"url_secours"`
}

// VerrouEtat protège un EtatLocal partagé entre goroutines (ports,
// tunnel) : le tenir pour en modifier un champ et pour l'écrire.
var VerrouEtat sync.Mutex

// LireEtat lit l'état local ; ok est faux si le fichier n'existe pas.
func LireEtat(chemin string) (EtatLocal, bool, error) {
	var e EtatLocal
	b, err := os.ReadFile(chemin)
	if errors.Is(err, fs.ErrNotExist) {
		return e, false, nil
	}
	if err != nil {
		return e, false, err
	}
	if err := json.Unmarshal(b, &e); err != nil {
		return e, false, fmt.Errorf("agentclient: %s illisible : %w", chemin, err)
	}
	return e, true, nil
}

// EcrireEtat écrit l'état local en 0600, par un fichier temporaire renommé.
func EcrireEtat(chemin string, e EtatLocal) error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return EcrireFichier(chemin, append(b, '\n'))
}

// EcrireFichier remplace chemin par b de façon atomique, en 0600.
func EcrireFichier(chemin string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(chemin), "."+filepath.Base(chemin)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, chemin); err != nil {
		return err
	}
	ok = true
	return nil
}
