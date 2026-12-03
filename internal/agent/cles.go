package agent

import (
	"errors"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Cles tient les clés SSH reçues du hub (cles_ssh.json) ; hors ligne, les
// dernières reçues restent valables. Tâche 8.
type Cles struct {
	dossier string
}

// ChargerCles relit les clés enregistrées sous dossier.
func ChargerCles(dossier string) (*Cles, error) { return &Cles{dossier: dossier}, nil }

// Gerer traite cles_ssh : enregistre la liste et répond cles_ssh.ok.
func (c *Cles) Gerer(m agentproto.Message, envoyer func(agentproto.Message) error) error {
	return errors.ErrUnsupported
}

// Autorisees rend les lignes de clés admises pour le compte local
// utilisateur (AuthorizedKeysCommand) : seulement des clés bien formées.
func (c *Cles) Autorisees(utilisateur string) []string { return nil }

// Proprietaire rend la clé d'empreinte donnée (« SHA256:… ») et son
// propriétaire.
func (c *Cles) Proprietaire(empreinte string) (agentproto.CleSSH, bool) {
	return agentproto.CleSSH{}, false
}
