package app

import "github.com/Ops-Lorva/relais/internal/agentproto"

// The hub's rules for a lite box (agentproto.ModeLite), applied by the
// gateway to every message and stream, and by the test doubles.

// LiteRefuses says whether a lite box that announced caps must not receive
// the hub → box message m: a type outside agentproto.LiteMessageAllowed, a
// stream LiteStreamRefused refuses, or a tool it did not announce.
func LiteRefuses(m agentproto.Message, caps []string) bool {
	if !agentproto.LiteMessageAllowed(m.Type) {
		return true
	}
	switch m.Type {
	case agentproto.TFluxOuvrir:
		var o agentproto.OuvrirFlux
		return m.Lire(&o) != nil || LiteStreamRefused(o, caps)
	case agentproto.TOutilLancer:
		var o agentproto.OutilLancer
		return m.Lire(&o) != nil || !HasCapability(caps, agentproto.ToolCapability(o.Type))
	}
	return false
}

// LiteStreamRefused says whether a lite box that announced caps must not
// receive the stream o. No web screen on a lite box in this version, even
// announced: the lite package does not ship it.
func LiteStreamRefused(o agentproto.OuvrirFlux, caps []string) bool {
	if !agentproto.LiteStreamAllowed(o) {
		return true
	}
	switch o.Type {
	case agentproto.TypeShell:
		return !HasCapability(caps, agentproto.CapShell)
	case agentproto.TypeTCP:
		return !HasCapability(caps, agentproto.CapTCP)
	}
	return true
}

// HasCapability says whether caps contains c.
func HasCapability(caps []string, c string) bool {
	for _, x := range caps {
		if x == c {
			return true
		}
	}
	return false
}
