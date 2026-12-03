// Package nm pilote NetworkManager par nmcli, sans root (règle polkit
// limitée à l'utilisateur relais). L'agent ne touche qu'aux connexions
// dont le nom commence par Prefixe. Tâche 4 pour le corps.
package nm

import (
	"context"
	"errors"
	"sync"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ErrHorsPrefixe : l'agent ne touche jamais une connexion hors Prefixe.
var ErrHorsPrefixe = errors.New("connexion hors du préfixe " + Prefixe)

// Prefixe des connexions NetworkManager posées par l'agent.
const Prefixe = "relais-"

// Spec décrit une connexion NetworkManager : une par interface et par
// VLAN d'un profil, plus le point d'accès du Wi‑Fi de gestion.
type Spec struct {
	Nom        string // Prefixe + …
	Type       string // "ethernet" | "vlan" | "wifi-ap"
	Interface  string // eth0, eth0.20, wlan0
	Parent     string // VLAN : interface porteuse
	VLAN       int
	Mode       string   // "dhcp" | "fixe" | "aucun" ; "partage" pour wifi-ap
	Adresses   []string // CIDR, la première est principale
	Passerelle string
	DNS        []string
	Routes     []agentproto.Route
	MTU        int
	Vitesse    int    // 0 = auto
	Duplex     string // "" | "half" | "full"
	SSID       string // wifi-ap
	MotDePasse string // wifi-ap, WPA2
	// Auto : NetworkManager la monte seul au démarrage (profil confirmé,
	// Wi‑Fi de gestion). Un profil en essai ne l'a pas : une coupure de
	// courant pendant l'essai ramène le précédent.
	Auto bool
	// SansDefaut : jamais de route par défaut par cette connexion (le
	// profil a sa passerelle ailleurs).
	SansDefaut bool
}

// Connexion est une connexion connue de NetworkManager : relais-*, ou
// étrangère (Etrangeres), alors repérée par son UUID.
type Connexion struct {
	Nom, UUID, Type, Interface string
	Active                     bool
}

// Lien est l'état d'une interface physique.
type Lien struct {
	Interface string
	Type      string   // "ethernet" | "wifi"
	Porteuse  bool     // câble branché, lien monté
	Adresses  []string // CIDR
}

// NM est l'accès à NetworkManager ; un faux le remplace dans les tests.
type NM interface {
	// Connexions liste les connexions relais-*.
	Connexions(ctx context.Context) ([]Connexion, error)
	// Poser crée la connexion s, ou la remplace si elle existe ; sans l'activer.
	Poser(ctx context.Context, s Spec) error
	Activer(ctx context.Context, nom string) error
	Desactiver(ctx context.Context, nom string) error
	// Automatique règle le montage de la connexion au démarrage.
	Automatique(ctx context.Context, nom string, auto bool) error
	// Etrangeres liste les connexions actives hors Prefixe (posées par
	// l'installateur ou l'administrateur), avec leur UUID.
	Etrangeres(ctx context.Context) ([]Connexion, error)
	// Reprendre réactive telle quelle la connexion d'UUID uuid : une
	// connexion étrangère n'est jamais modifiée ni supprimée.
	Reprendre(ctx context.Context, uuid string) error
	// Liens rend l'état des interfaces physiques.
	Liens(ctx context.Context) ([]Lien, error)
	// Joindre dit si adresse répond par iface, au ping ou à l'ARP.
	Joindre(ctx context.Context, iface, adresse string) (bool, error)
	// Clients compte les clients du point d'accès iface.
	Clients(ctx context.Context, iface string) (int, error)
	// EteindreRadio éteint la radio Wi‑Fi (toutes les interfaces Wi‑Fi) ;
	// Activer la rallume pour un point d'accès.
	EteindreRadio(ctx context.Context) error
}

// Nmcli rend l'accès à NetworkManager par la commande nmcli, lancée par x.
func Nmcli(x systeme.Executeur) NM { return &nmcli{x: x, cles: map[string]string{}} }

type nmcli struct {
	x systeme.Executeur

	mu sync.Mutex
	// cles des points d'accès posés, remises à NetworkManager par
	// passwd-file à l'activation : jamais en argument, lisible de tous
	// dans /proc.
	cles map[string]string
}
