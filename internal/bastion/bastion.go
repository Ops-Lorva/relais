// Package bastion est le serveur SSH du hub : il n'accepte que les clés
// des profils et le seul rebond (direct-tcpip) vers le sshd d'un boîtier
// visible, relayé dans un flux tcp du lien agent. Le chiffrement SSH
// reste de bout en bout entre le poste et le boîtier.
package bastion

import (
	"context"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Demarrer écoute sur d.Cfg.SSHListen (vide : rien) et sert les rebonds
// jusqu'à la fin de ctx, sans bloquer ; l'erreur dit que l'écoute est
// impossible. Bouchon jusqu'à la tâche 3 du jalon 4 : n'écoute pas.
func Demarrer(ctx context.Context, d *app.Deps) error {
	return nil
}
