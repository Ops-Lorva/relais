package agent

import (
	"encoding/json"
	"os"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// CheminInstallation is the configuration written by deploy/install.sh,
// read by the agent, never rewritten by it.
const CheminInstallation = "/etc/relais/installation.json"

// Installation carries the local values from before attachment, chosen at
// installation; the hub's settings replace them afterwards.
type Installation struct {
	WifiSSID        string `json:"wifi_ssid"`
	WifiMdp         string `json:"wifi_mdp"`
	Fuseau          string `json:"fuseau"`
	SSHMotDePasse   bool   `json:"ssh_mot_de_passe"`
	WebReseauClient string `json:"web_reseau_client"` // "non" | "technicien"
	// Mode is agentproto.ModeLite when install-lite.sh installed the agent
	// on a shared host; empty: full box.
	Mode string `json:"mode,omitempty"`
}

// Lite says whether the installation is a lite one: the full service
// must then refuse to start.
func (inst Installation) Lite() bool { return inst.Mode == agentproto.ModeLite }

// LireInstallation reads the installation configuration; os.ErrNotExist
// if install.sh did not write it.
func LireInstallation(chemin string) (Installation, error) {
	var inst Installation
	b, err := os.ReadFile(chemin)
	if err != nil {
		return inst, err
	}
	return inst, json.Unmarshal(b, &inst)
}

// fuseauParDefaut: without a known time zone (unreadable installation).
const fuseauParDefaut = "UTC"

// sure returns inst with safe values where it has no known one: web page
// closed to the client network, UTC. SSH with password, at zero, is
// already closed.
func (inst Installation) sure() Installation {
	if inst.WebReseauClient != "technicien" {
		inst.WebReseauClient = "non"
	}
	if inst.Fuseau == "" {
		inst.Fuseau = fuseauParDefaut
	}
	return inst
}
