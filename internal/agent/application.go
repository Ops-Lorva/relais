package agent

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/Ops-Lorva/relais/internal/agentproto"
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

// AppliquerReglages traduit les réglages en demande à l'aide root
// (systeme.EcrireDemande) : ceux du hub, ou ceux d'inst si r.Version vaut
// 0. Rend l'état connu aussitôt ; le résultat de l'aide arrive ensuite,
// lu par LireEtatReglages. Tâche 3.
func AppliquerReglages(dossier string, r agentproto.Reglages, inst Installation) (agentproto.EtatReglages, error) {
	return agentproto.EtatReglages{Version: r.Version}, errors.ErrUnsupported
}

// LireEtatReglages rend l'état d'application des derniers réglages
// (etat.reglages) ; nil tant que rien n'a été demandé. Tâche 3.
func LireEtatReglages(dossier string) *agentproto.EtatReglages {
	return nil
}
