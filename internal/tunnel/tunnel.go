// Package tunnel sert le tunnel WireGuard du hub, en espace utilisateur :
// les boîtiers joignent /agent/v1 par le tunnel. Tant que le serveur n'est
// pas en place, le tunnel reste inactif et les boîtiers passent par l'URL
// publique.
package tunnel

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/netip"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// ErrInactif est rendue par les opérations d'un tunnel inactif.
var ErrInactif = errors.New("tunnel: inactif")

// Tunnel est le serveur WireGuard du hub ; il implémente app.Tunnel.
type Tunnel struct {
	d *app.Deps
}

var _ app.Tunnel = (*Tunnel)(nil)

// New rend le tunnel du hub, configuré d'après d.Cfg et les réglages.
func New(d *app.Deps) (*Tunnel, error) {
	return &Tunnel{d: d}, nil
}

// Demarrer monte le tunnel et y sert agents (le gestionnaire de /agent/v1)
// en arrière-plan jusqu'à la fin de ctx. Sans tunnel configuré, ne fait
// rien ; une erreur dit que le tunnel configuré n'a pas pu monter.
func (t *Tunnel) Demarrer(ctx context.Context, agents http.Handler) error {
	return nil
}

// Register monte les pages du tunnel.
func Register(mux *http.ServeMux, d *app.Deps) {}

func (t *Tunnel) Actif() bool { return false }

func (t *Tunnel) AttribuerIP(ctx context.Context, tx *sql.Tx) (netip.Addr, error) {
	return netip.Addr{}, ErrInactif
}

func (t *Tunnel) AjouterPair(ctx context.Context, boitierID int64, cle string, ip netip.Addr) error {
	return ErrInactif
}

func (t *Tunnel) RetirerPair(ctx context.Context, boitierID int64) error {
	return ErrInactif
}

func (t *Tunnel) ConfigBoitier(ctx context.Context, boitierID int64) (agentproto.Tunnel, error) {
	return agentproto.Tunnel{}, ErrInactif
}
