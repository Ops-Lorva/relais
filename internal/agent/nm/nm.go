// Package nm drives NetworkManager through nmcli, without root (polkit
// rule limited to the relais user). The agent only touches connections
// whose name starts with Prefixe. Task 4 for the body.
package nm

import (
	"context"
	"errors"
	"sync"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ErrHorsPrefixe: the agent never touches a connection outside Prefixe.
var ErrHorsPrefixe = errors.New("connexion hors du préfixe " + Prefixe)

// Prefixe of the NetworkManager connections set by the agent.
const Prefixe = "relais-"

// Spec describes a NetworkManager connection: one per interface and per
// VLAN of a profile, plus the access point of the management Wi‑Fi.
type Spec struct {
	Nom        string // Prefixe + …
	Type       string // "ethernet" | "vlan" | "wifi-ap"
	Interface  string // eth0, eth0.20, wlan0
	Parent     string // VLAN: parent interface
	VLAN       int
	Mode       string   // "dhcp" | "fixe" | "aucun"; "partage" for wifi-ap
	Adresses   []string // CIDR, the first one is primary
	Passerelle string
	DNS        []string
	Routes     []agentproto.Route
	MTU        int
	Vitesse    int    // 0 = auto
	Duplex     string // "" | "half" | "full"
	SSID       string // wifi-ap
	MotDePasse string // wifi-ap, WPA2
	// Auto: NetworkManager brings it up on its own at boot (confirmed
	// profile, management Wi‑Fi). A profile on trial does not have it: a
	// power cut during the trial brings back the previous one.
	Auto bool
	// SansDefaut: never a default route through this connection (the profile
	// has its gateway elsewhere).
	SansDefaut bool
}

// Connexion is a connection known to NetworkManager: relais-*, or foreign
// (Etrangeres), then identified by its UUID.
type Connexion struct {
	Nom, UUID, Type, Interface string
	Active                     bool
}

// Lien is the state of a physical interface.
type Lien struct {
	Interface string
	Type      string   // "ethernet" | "wifi"
	Porteuse  bool     // cable plugged in, link up
	Adresses  []string // CIDR
}

// NM is the access to NetworkManager; a fake replaces it in tests.
type NM interface {
	// Connexions lists the relais-* connections.
	Connexions(ctx context.Context) ([]Connexion, error)
	// Poser creates connection s, or replaces it if it exists; without
	// activating it.
	Poser(ctx context.Context, s Spec) error
	Activer(ctx context.Context, nom string) error
	Desactiver(ctx context.Context, nom string) error
	// Automatique sets whether the connection is brought up at boot.
	Automatique(ctx context.Context, nom string, auto bool) error
	// Etrangeres lists the active connections outside Prefixe (set by the
	// installer or the administrator), with their UUID.
	Etrangeres(ctx context.Context) ([]Connexion, error)
	// Reprendre reactivates as is the connection with UUID uuid: a foreign
	// connection is never modified nor deleted.
	Reprendre(ctx context.Context, uuid string) error
	// Liens returns the state of the physical interfaces.
	Liens(ctx context.Context) ([]Lien, error)
	// Joindre says whether adresse answers through iface, to ping or to ARP.
	Joindre(ctx context.Context, iface, adresse string) (bool, error)
	// Clients counts the clients of access point iface.
	Clients(ctx context.Context, iface string) (int, error)
	// EteindreRadio switches off the Wi‑Fi radio (all Wi‑Fi interfaces);
	// Activer switches it back on for an access point.
	EteindreRadio(ctx context.Context) error
}

// Nmcli returns the access to NetworkManager through the nmcli command,
// run by x.
func Nmcli(x systeme.Executeur) NM { return &nmcli{x: x, cles: map[string]string{}} }

type nmcli struct {
	x systeme.Executeur

	mu sync.Mutex
	// keys of the access points set, handed to NetworkManager by passwd-file
	// at activation: never as an argument, readable by all in /proc.
	cles map[string]string
}
