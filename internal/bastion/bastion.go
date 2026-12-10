// Package bastion is the hub's SSH server: it only accepts the profiles'
// keys and the single jump (direct-tcpip) to the sshd of a visible box,
// relayed in a tcp stream of the agent link. SSH encryption stays end to
// end between the workstation and the box.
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

// Demarrer listens at LirePublication's address (RELAIS_SSH_LISTEN=off:
// nothing) and serves the jumps until the end of ctx, without blocking;
// if the port chosen in the database does not open, the environment's is
// used. The error says listening is impossible. The server is registered
// with acces, which closes the jumps of a user who loses access to a box,
// and set in d.Rebond.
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
