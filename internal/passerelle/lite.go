package passerelle

import (
	"context"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// Lite says whether the box is lite: its connection's mode when online,
// otherwise the recorded boitiers.mode.
func (p *Passerelle) Lite(boitierID int64) bool {
	if c := p.connexion(boitierID); c != nil {
		return c.lite
	}
	var mode string
	err := p.d.DB.QueryRowContext(context.Background(), `SELECT mode FROM boitiers WHERE id = ?`, boitierID).Scan(&mode)
	return err == nil && mode == agentproto.ModeLite
}

// Capabilities returns what the connected lite box announced.
func (p *Passerelle) Capabilities(boitierID int64) []string {
	c := p.connexion(boitierID)
	if c == nil || !c.lite {
		return nil
	}
	return append([]string(nil), c.capabilities...)
}

// refuses is the gateway's single lite checkpoint: every message written
// to a box (Envoyer, Diffuser, the streams) goes through it.
func (c *connexion) refuses(m agentproto.Message) bool {
	return c.lite && app.LiteRefuses(m, c.capabilities)
}
