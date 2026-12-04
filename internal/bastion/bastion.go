// Package bastion est le serveur SSH du hub : il n'accepte que les clés
// des profils et le seul rebond (direct-tcpip) vers le sshd d'un boîtier
// visible, relayé dans un flux tcp du lien agent. Le chiffrement SSH
// reste de bout en bout entre le poste et le boîtier.
package bastion

import (
	"context"
	"embed"
	"log"
	"net"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Demarrer écoute à l'adresse de LirePublication (RELAIS_SSH_LISTEN=off :
// rien) et sert les rebonds jusqu'à la fin de ctx, sans bloquer ; si le
// port choisi en base ne s'ouvre pas, celui de l'environnement sert.
// L'erreur dit que l'écoute est impossible. Le serveur est enregistré
// auprès d'acces, qui ferme les rebonds d'un utilisateur qui perd l'accès
// à un boîtier, et posé dans d.Rebond.
func Demarrer(ctx context.Context, d *app.Deps) error {
	p, err := LirePublication(ctx, d)
	if err != nil || p.Coupe {
		return err
	}
	s, err := NouveauServeur(ctx, d)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", p.Ecoute)
	if err != nil && p.Ecoute != d.Cfg.SSHListen {
		log.Printf("bastion: port %s des réglages : %v ; repli sur %s", p.Port, err, d.Cfg.SSHListen)
		ln, err = net.Listen("tcp", d.Cfg.SSHListen)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ecoute = ln
	s.mu.Unlock()
	acces.Enregistrer(s)
	d.Rebond = s
	log.Printf("bastion: rebond SSH sur %s", ln.Addr())
	go s.Servir(ctx, ln)
	return nil
}
