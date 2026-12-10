package agent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fichierCles keeps the last list of keys received from the hub (0640).
const fichierCles = "cles_ssh.json"

// UtilisateurCles is the only local account that admits the hub's keys.
const UtilisateurCles = "tech"

// Cles holds the SSH keys received from the hub (cles_ssh.json); offline,
// the last ones received remain valid.
type Cles struct {
	dossier string

	mu    sync.Mutex
	liste agentproto.ClesSSH
}

// ChargerCles rereads the keys recorded under dossier; empty list if
// there are none.
func ChargerCles(dossier string) (*Cles, error) {
	c := &Cles{dossier: dossier}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierCles))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &c.liste); err != nil {
		return nil, err
	}
	return c, nil
}

// Gerer handles cles_ssh: records the list and answers cles_ssh.ok.
func (c *Cles) Gerer(m agentproto.Message, envoyer func(agentproto.Message) error) error {
	var l agentproto.ClesSSH
	if err := m.Lire(&l); err != nil {
		return err
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	chemin := filepath.Join(c.dossier, fichierCles)
	c.mu.Lock()
	err = agentclient.EcrireFichier(chemin, append(b, '\n'))
	if err == nil {
		err = os.Chmod(chemin, 0o640)
	}
	if err == nil {
		c.liste = l
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	ok, err := agentproto.Nouveau(agentproto.TClesSSHOK, agentproto.ClesSSHOK{Version: l.Version})
	if err != nil {
		return err
	}
	return envoyer(ok)
}

// Version returns the version of the list.
func (c *Cles) Version() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.liste.Version
}

// Autorisees returns the key lines allowed for the local account
// utilisateur (AuthorizedKeysCommand): only well-formed keys, rebuilt
// from their type and their blob.
func (c *Cles) Autorisees(utilisateur string) []string {
	if utilisateur != UtilisateurCles {
		return nil
	}
	var lignes []string
	for _, k := range c.valides() {
		lignes = append(lignes, k.Ligne)
	}
	return lignes
}

// Proprietaire returns the key with the given fingerprint ("SHA256:…")
// and its owner.
func (c *Cles) Proprietaire(empreinte string) (agentproto.CleSSH, bool) {
	for _, k := range c.valides() {
		if k.Empreinte == empreinte {
			return k, true
		}
	}
	return agentproto.CleSSH{}, false
}

// valides returns the well-formed keys of the list, line rebuilt.
func (c *Cles) valides() []agentproto.CleSSH {
	c.mu.Lock()
	defer c.mu.Unlock()
	var cles []agentproto.CleSSH
	for _, k := range c.liste.Cles {
		ligne, empreinte, ok := cleBienFormee(k.Ligne)
		if !ok || empreinte != k.Empreinte {
			continue
		}
		k.Ligne = ligne
		cles = append(cles, k)
	}
	return cles
}

// cleBienFormee reads a "type blob" line, without options or comment, and
// returns the line rebuilt from the decoded key and its fingerprint. A
// certificate, a type that does not match the blob or any extra character
// gets it refused.
func cleBienFormee(ligne string) (string, string, bool) {
	typ, blob, ok := strings.Cut(ligne, " ")
	if !ok || typ == "" || strings.ContainsAny(blob, " \t\r\n") {
		return "", "", false
	}
	brut, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return "", "", false
	}
	pub, err := ssh.ParsePublicKey(brut)
	if err != nil || pub.Type() != typ {
		return "", "", false
	}
	if _, cert := pub.(*ssh.Certificate); cert {
		return "", "", false
	}
	return pub.Type() + " " + base64.StdEncoding.EncodeToString(pub.Marshal()), ssh.FingerprintSHA256(pub), true
}
