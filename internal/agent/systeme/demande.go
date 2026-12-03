// Package systeme porte ce qui exige root sur le boîtier : pare-feu
// (nftables), SSH par mot de passe, fuseau, NTP. L'agent, non root, écrit
// une demande JSON (EcrireDemande) ; l'unité root relais-systeme, lancée
// par relais-systeme.path, l'applique (relais-agent systeme appliquer,
// voir Appliquer) après l'avoir revalidée en entier, et écrit son
// résultat. Aucune chaîne de la demande ne passe par un shell.
package systeme

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// Fichiers d'échange, relatifs au dossier d'état de l'agent.
const (
	FichierDemande  = "systeme/demande.json"
	FichierResultat = "systeme/resultat.json"
)

// Demande est ce que l'agent demande d'appliquer au système. Version 0 :
// valeurs d'installation (/etc/relais/installation.json), avant tout
// réglage du hub.
type Demande struct {
	Version         int64    `json:"version"`
	WebReseauClient string   `json:"web_reseau_client"` // "non" | "technicien"
	SSHMotDePasse   bool     `json:"ssh_mot_de_passe"`
	Fuseau          string   `json:"fuseau"`         // un de reglages.Fuseaux
	NTP             []string `json:"ntp"`            // serveurs ; vide : ceux de Debian
	ReseauxPrives   []string `json:"reseaux_prives"` // CIDR privés des profils actifs, ouverts sur eth0 selon WebReseauClient
}

// Resultat est écrit par Appliquer après chaque demande.
type Resultat struct {
	Version int64  `json:"version"`
	OK      bool   `json:"ok"`
	Erreur  string `json:"erreur"`
	Quand   int64  `json:"quand"`
}

// EcrireDemande écrit d dans dossier/systeme/demande.json : fichier
// temporaire 0600 renommé, pour un seul déclenchement de l'unité .path
// et jamais une demande à moitié écrite.
func EcrireDemande(dossier string, d Demande) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	chemin := filepath.Join(dossier, FichierDemande)
	if err := os.MkdirAll(filepath.Dir(chemin), 0o700); err != nil {
		return err
	}
	return agentclient.EcrireFichier(chemin, append(b, '\n'))
}

// LireResultat lit le dernier résultat ; faux s'il n'y en a pas encore.
func LireResultat(dossier string) (Resultat, bool, error) {
	b, err := agentclient.LireFichier(filepath.Join(dossier, FichierResultat))
	if errors.Is(err, os.ErrNotExist) {
		return Resultat{}, false, nil
	}
	if err != nil {
		return Resultat{}, false, err
	}
	var r Resultat
	if err := json.Unmarshal(b, &r); err != nil {
		return Resultat{}, false, err
	}
	return r, true, nil
}

// Executeur lance une commande système, arguments séparés, sans shell.
// Remplacé par un faux dans les tests ; nm et outils s'en servent aussi.
type Executeur interface {
	Lancer(ctx context.Context, nom string, args ...string) ([]byte, error)
}

// ExecuteurSysteme lance réellement la commande et rend sa sortie
// standard ; en cas d'échec, l'erreur porte la sortie d'erreur.
type ExecuteurSysteme struct{}

func (ExecuteurSysteme) Lancer(ctx context.Context, nom string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, nom, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	sortie, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return sortie, fmt.Errorf("%s : %w : %s", nom, err, msg)
		}
		return sortie, fmt.Errorf("%s : %w", nom, err)
	}
	return sortie, nil
}
