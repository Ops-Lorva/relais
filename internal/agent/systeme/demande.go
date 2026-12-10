// Package systeme carries what requires root on the box: firewall
// (nftables), SSH by password, time zone, NTP. The agent, not root,
// writes a JSON request (EcrireDemande); the root unit relais-systeme,
// started by relais-systeme.path, applies it (relais-agent systeme
// appliquer, see Appliquer) after validating it again entirely, and
// writes its result. No string of the request goes through a shell.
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

// Exchange files, relative to the agent's state folder.
const (
	FichierDemande  = "systeme/demande.json"
	FichierResultat = "systeme/resultat.json"
)

// Demande is what the agent asks to apply to the system. Version 0:
// installation values (/etc/relais/installation.json), before any hub
// setting.
type Demande struct {
	Version         int64    `json:"version"`
	WebReseauClient string   `json:"web_reseau_client"` // "non" | "technicien"
	SSHMotDePasse   bool     `json:"ssh_mot_de_passe"`
	Fuseau          string   `json:"fuseau"`         // one of reglages.Fuseaux
	NTP             []string `json:"ntp"`            // servers; empty: Debian's
	ReseauxPrives   []string `json:"reseaux_prives"` // private CIDRs of the active profiles, opened on eth0 according to WebReseauClient
}

// Resultat is written by Appliquer after each request.
type Resultat struct {
	Version int64  `json:"version"`
	OK      bool   `json:"ok"`
	Erreur  string `json:"erreur"`
	Quand   int64  `json:"quand"`
}

// EcrireDemande writes d into dossier/systeme/demande.json: temporary
// 0600 file renamed, for a single trigger of the .path unit and never a
// half-written request.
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

// LireResultat reads the last result; false if there is none yet.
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

// Executeur runs a system command, separate arguments, without a shell.
// Replaced by a fake in tests; nm and outils use it too.
type Executeur interface {
	Lancer(ctx context.Context, nom string, args ...string) ([]byte, error)
}

// ExecuteurSysteme really runs the command and returns its standard
// output; on failure, the error carries the error output.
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
