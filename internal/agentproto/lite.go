package agentproto

import "errors"

// Lite mode: the agent installed on a server that already has another job
// (a UniFi controller, for instance). It changes nothing on its host: no
// network profile, firewall, settings, technicians, SSH keys, tunnel
// interface, files served, scripts or update. It only relays streams to
// the site's devices and runs the network tools. This file is the single
// contract shared by the hub and the agent.

// ModeLite is the value of Bonjour.Mode and DemandeAppairage.Mode sent by
// a lite agent; empty: full agent.
const ModeLite = "lite"

// ErrLiteRefused is returned for a message or a stream that a lite box
// does not serve.
var ErrLiteRefused = errors.New("agentproto: refused by a " + ModeLite + " box")

// Capabilities announced by a lite agent in Bonjour.Capabilities: what it
// can actually serve on its host.
const (
	CapShell          = "shell"
	CapTCP            = "tcp"
	CapWeb            = "web"
	CapToolPing       = "tool." + OutilPing
	CapToolTraceroute = "tool." + OutilTraceroute
	CapToolDNS        = "tool." + OutilDNS
	CapToolScan       = "tool." + OutilScan
	CapToolCapture    = "tool." + OutilCapture
)

// ToolCapability returns the capability that serves a tool type
// (OutilLancer.Type).
func ToolCapability(tool string) string { return "tool." + tool }

// liteMessages are the hub → box messages a lite box serves.
var liteMessages = map[string]bool{
	TBienvenue:    true,
	TFluxOuvrir:   true,
	TFluxTaille:   true,
	TFluxFermer:   true,
	TFluxBreak:    true,
	TOutilLancer:  true,
	TOutilArreter: true,
}

// LiteMessageAllowed says whether a lite box serves the hub → box message
// of type t. flux.ouvrir is further checked by LiteStreamAllowed.
func LiteMessageAllowed(t string) bool { return liteMessages[t] }

// LiteStreamAllowed says whether a lite box serves the stream o: a shell,
// a tcp stream to a device's private address (never CibleSSH: the jump
// would land on the host's own sshd), or a web screen on a device's page.
// Never a console.
func LiteStreamAllowed(o OuvrirFlux) bool {
	switch o.Type {
	case TypeShell:
		return true
	case TypeTCP:
		return o.Cible != CibleSSH && CibleValide(o.Cible)
	case TypeWeb:
		c, ok := CibleWeb(o.Cible)
		return ok && c == o.Cible
	}
	return false
}
