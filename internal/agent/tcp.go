package agent

import (
	"context"
	"errors"
	"net"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// delaiTCP borne l'ouverture d'un flux tcp.
const delaiTCP = 5 * time.Second

// ouvrirTCP relie un flux tcp au sshd du boîtier : CibleSSH et rien
// d'autre, comparée telle quelle (aucune résolution ni normalisation).
func (f *Fournisseur) ouvrirTCP(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if o.Cible != agentproto.CibleSSH {
		return nil, ErrCibleRefusee
	}
	ctx, fin := context.WithTimeout(ctx, delaiTCP)
	defer fin()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", f.cibleTCP)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil, ErrConnexionRefusee
	}
	if err != nil {
		return nil, err
	}
	return fluxTCP{c}, nil
}

// fluxTCP porte les octets d'une connexion tcp, sans autre encodage. Pas de
// demi-fermeture : la fin de lecture ferme tout le flux (EOF, « fin du flux »).
type fluxTCP struct{ net.Conn }

func (fluxTCP) Taille(cols, lignes int) error { return nil }
func (fluxTCP) Break() error                  { return nil }
