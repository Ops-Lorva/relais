// Package app carries the hub's shared dependencies and the contracts
// between packages: configuration, access to the boxes, current user.
package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// Version is replaced at build time by -ldflags "-X …/internal/app.Version=…".
var Version = "dev"

// Config is the hub configuration, read from the environment by ChargerConfig.
type Config struct {
	Ecoute         string // RELAIS_LISTEN
	EcouteAgents   string // RELAIS_AGENT_LISTEN
	Donnees        string // RELAIS_DATA_DIR
	URLAgent       string // RELAIS_AGENT_URL, fallback URL handed to the boxes
	CookieSecure   bool   // RELAIS_COOKIE_SECURE
	AuditStdout    bool   // RELAIS_AUDIT_STDOUT: audit log copied to stdout
	TailleMaxEnvoi int64  // RELAIS_MAX_UPLOAD
	URLOUI         string // RELAIS_OUI_URL: registry of MAC prefixes, "off" to download nothing
	// ProxiesFiables: RELAIS_TRUSTED_PROXIES, proxies whose X-Forwarded-For
	// is trusted (see AdresseClient).
	ProxiesFiables []netip.Prefix
	// URLPublique: RELAIS_PUBLIC_URL, public scheme and host of the hub,
	// without a path. Default: those of RELAIS_AGENT_URL if it is https.
	URLPublique string
	// RPID: RELAIS_WEBAUTHN_RP_ID, defaults to the host of URLPublique; when
	// empty, passkeys are disabled.
	RPID string
	// WGEndpoint: RELAIS_WG_ENDPOINT, host:port of the tunnel as seen from
	// the boxes; when empty, the tunnel is disabled.
	WGEndpoint string
	WGPort     int // RELAIS_WG_PORT, UDP listening port inside the container
	// ReseauxHote: RELAIS_HOST_NETWORKS, networks of the host that the
	// tunnel's network must not overlap.
	ReseauxHote []netip.Prefix
	// SSHListen: RELAIS_SSH_LISTEN, listening address of the SSH jump host,
	// ":2222" by default; empty (RELAIS_SSH_LISTEN=off), jump host disabled.
	SSHListen string
	// SSHHote, SSHPort: RELAIS_SSH_HOST, public name (or address) and port
	// of the jump host shown in /profile, when the host of URLPublique goes
	// through an HTTP proxy or Docker publishes another port. Empty: host
	// of URLPublique, port of SSHListen.
	SSHHote, SSHPort string
	// Sauvegardes: RELAIS_BACKUP_DIR, folder of the backup archives, a
	// volume separate from Donnees.
	Sauvegardes string
	// ScreenSocket: RELAIS_SCREEN_SOCKET, screen.sock of relais-screen,
	// which then renders the web screens of every box; empty: the boxes
	// render them (docs/web-screen-hub.md).
	ScreenSocket string
	// ScreenProxy: RELAIS_SCREEN_PROXY, where the hub listens for the
	// browsers of relais-screen; proxy.sock next to ScreenSocket by
	// default. Empty when ScreenSocket is.
	ScreenProxy string
	SourceCle   string // "env" | "fichier"
	// FichierCle: RELAIS_MASTER_KEY_FILE, empty if the key comes from the
	// environment; never included in a backup.
	FichierCle string
	Cle        []byte // master key, 32 bytes
	// DepotAgent: RELAIS_AGENT_APT_URL, APT repository whose signed index
	// authenticates the agent packages fetched; when empty, the official
	// repository (depotapt.URLOfficielle).
	DepotAgent string
	// ClesDepotAgent: content of RELAIS_AGENT_APT_KEY_FILE, armored public
	// key of that repository; when empty, the official key built into the binary.
	ClesDepotAgent []byte
}

// Deps groups what the feature packages need.
type Deps struct {
	DB     *sql.DB
	Cles   *chiffrement.Trousseau
	Agents Agents
	Cfg    Config
	// Evenements receives the facts published by the packages; nil accepted.
	Evenements *evenements.Bus
	// Tunnel is the hub's WireGuard server.
	Tunnel Tunnel
	// Rebond is the SSH jump host listener; nil if it is not running.
	Rebond Rebond
}

// Rebond is the hub's SSH jump host listener, as seen from the settings pages.
type Rebond interface {
	// Ecoute returns the address of the current listener, empty if there is none.
	Ecoute() string
	// Rouvrir opens the listener on adresse then closes the old one; on
	// failure, the old one stays open. Established connections remain.
	Rouvrir(adresse string) error
}

// Agents is the access to the connected boxes, provided by the gateway.
type Agents interface {
	// EnLigne says whether the box has an open agent connection.
	EnLigne(boitierID int64) bool
	// OuvrirFlux opens a stream on the box; o.Canal is ignored, the gateway
	// assigns the channel.
	OuvrirFlux(ctx context.Context, boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error)
	// Envoyer sends a text message to a connected box.
	Envoyer(boitierID int64, m agentproto.Message) error
	// Diffuser sends a message to all connected boxes and returns the number
	// of boxes reached.
	Diffuser(m agentproto.Message) int
	// SurConnexion registers a hook called for each box that connects
	// (after its hello).
	SurConnexion(f func(boitierID int64))
	// SurMessage registers a hook called for each message of type t that the
	// gateway does not handle itself, outside the read loop but in the order
	// of reception, one message after the other per box.
	SurMessage(t string, f func(boitierID int64, m agentproto.Message))
	// SurEtat registers a hook called for each state reported by a box
	// (bonjour then etat), after it is recorded, in the order of reception;
	// the hook must not block.
	SurEtat(f func(boitierID int64, e agentproto.Etat))
	// Fermer closes the box's connection (revocation); no effect if it is
	// offline.
	Fermer(boitierID int64, raison string)
	// Adresse returns the source IP of the box's current connection, the
	// zero value if it is offline.
	Adresse(boitierID int64) netip.Addr
	// ViaTunnel says whether the box's current connection goes through the
	// WireGuard tunnel; false on fallback (public URL) or offline.
	ViaTunnel(boitierID int64) bool
	// Lite says whether the box is a lite box (agentproto.ModeLite): as
	// announced by its current connection, otherwise as recorded. Envoyer,
	// Diffuser and OuvrirFlux already refuse what it does not serve
	// (LiteRefuses); the features use Lite to skip it without an error.
	Lite(boitierID int64) bool
	// Capabilities returns what a connected lite box announced
	// (agentproto.CapShell…); nil for a full or offline box.
	Capabilities(boitierID int64) []string
}

// Tunnel is the hub's WireGuard server, as seen from the feature packages.
type Tunnel interface {
	// Actif says whether the tunnel is configured and started.
	Actif() bool
	// AttribuerIP reserves a free address in the tunnel's network, within tx.
	AttribuerIP(ctx context.Context, tx *sql.Tx) (netip.Addr, error)
	// AjouterPair declares the box's WireGuard public key and its IP.
	AjouterPair(ctx context.Context, boitierID int64, cle string, ip netip.Addr) error
	// RetirerPair removes the box's peer.
	RetirerPair(ctx context.Context, boitierID int64) error
	// ConfigBoitier returns the tunnel configuration to hand to the box.
	ConfigBoitier(ctx context.Context, boitierID int64) (agentproto.Tunnel, error)
}

// Utilisateur is the logged-in user, placed in the request context.
type Utilisateur struct {
	ID        int64
	Nom       string
	Email     string
	Role      string // "admin" (Administrateur group) | "technicien" (any other group)
	TousSites bool
	Sites     []int64 // sites allowed when TousSites is false
	Droits    Droits  // rights of the account's group (internal/droits)
	// Client: customer account (Role "client"), which only reads the
	// documentation of ClientSites; no right, no box, no other site.
	Client      bool
	ClientSites []int64
}

// RoleClient is the Role of a client account.
const RoleClient = "client"

// IsClient says whether the user is a client account.
func (u *Utilisateur) IsClient() bool {
	return u != nil && (u.Client || u.Role == RoleClient)
}

// EstAdmin says whether the user belongs to the Administrateur group:
// all rights, all sites.
func (u *Utilisateur) EstAdmin() bool {
	return u != nil && u.Role == "admin" && !u.IsClient()
}

// Peut says whether the user has the right (code from internal/droits).
func (u *Utilisateur) Peut(droit string) bool {
	switch {
	case u == nil, u.IsClient():
		return false
	case u.EstAdmin():
		return true
	case !u.Droits[droit]:
		return false
	}
	// Management and administration apply to the whole hub: an account
	// limited to certain sites only keeps the field rights.
	return u.TousSites || droits.Terrain(droit)
}

// PeutUn says whether the user has at least one of the rights.
func (u *Utilisateur) PeutUn(droits ...string) bool {
	for _, d := range droits {
		if u.Peut(d) {
			return true
		}
	}
	return false
}

// Droits is the set of rights of an account. It is read from the droits
// column of the utilisateur_droits view ("a,b,c").
type Droits map[string]bool

// Scan reads the list "a,b,c".
func (d *Droits) Scan(v any) error {
	var s string
	switch x := v.(type) {
	case nil:
	case string:
		s = x
	case []byte:
		s = string(x)
	default:
		return fmt.Errorf("droits : type %T inattendu", v)
	}
	*d = Droits{}
	for _, c := range strings.Split(s, ",") {
		if c != "" {
			(*d)[c] = true
		}
	}
	return nil
}
