package agent

import (
	"encoding/json"
	"os"
)

// CheminInstallation est la configuration écrite par deploy/install.sh,
// lue par l'agent, jamais réécrite par lui.
const CheminInstallation = "/etc/relais/installation.json"

// Installation porte les valeurs locales d'avant rattachement, choisies à
// l'installation ; les réglages du hub les remplacent ensuite.
type Installation struct {
	WifiSSID        string `json:"wifi_ssid"`
	WifiMdp         string `json:"wifi_mdp"`
	Fuseau          string `json:"fuseau"`
	SSHMotDePasse   bool   `json:"ssh_mot_de_passe"`
	WebReseauClient string `json:"web_reseau_client"` // "non" | "technicien"
}

// LireInstallation lit la configuration d'installation ; os.ErrNotExist
// si install.sh ne l'a pas écrite.
func LireInstallation(chemin string) (Installation, error) {
	var inst Installation
	b, err := os.ReadFile(chemin)
	if err != nil {
		return inst, err
	}
	return inst, json.Unmarshal(b, &inst)
}

// fuseauParDefaut : sans fuseau connu (installation illisible).
const fuseauParDefaut = "UTC"

// sure rend inst avec des valeurs sûres là où elle n'en a pas de connue :
// page web fermée au réseau client, UTC. Le SSH par mot de passe, à zéro,
// est déjà fermé.
func (inst Installation) sure() Installation {
	if inst.WebReseauClient != "technicien" {
		inst.WebReseauClient = "non"
	}
	if inst.Fuseau == "" {
		inst.Fuseau = fuseauParDefaut
	}
	return inst
}
