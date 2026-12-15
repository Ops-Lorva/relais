// Package agentproto describes the protocol between the hub and the boxes:
// JSON control messages in text frames, terminal streams in binary frames
// multiplexed by channel. Reference: docs/protocole-agent.md.
package agentproto

import (
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"strings"

	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/pin"
)

// VersionProto is the protocol version announced in bonjour.
const VersionProto = 1

// Text message types.
const (
	// box → hub
	TBonjour    = "bonjour"
	TEtat       = "etat"
	TFluxOuvert = "flux.ouvert"
	TFluxFerme  = "flux.ferme"
	TReglagesOK = "reglages.ok"
	TErreur     = "erreur"

	TTunnelOK      = "tunnel.ok"
	TTechniciensOK = "techniciens.ok"
	TTechnicien    = "technicien"
	TFichierPret   = "fichier.pret"
	TFichierErreur = "fichier.erreur"

	TProfilsOK    = "profils.ok"
	TProfilEtat   = "profil.etat"
	TProfilLocal  = "profil.local"
	TClesSSHOK    = "cles_ssh.ok"
	TSSHConnexion = "ssh.connexion"

	TOutilLigne = "outil.ligne"
	TOutilFin   = "outil.fin"

	// hub → box
	TBienvenue  = "bienvenue"
	TFluxOuvrir = "flux.ouvrir"
	TFluxTaille = "flux.taille"
	TFluxFermer = "flux.fermer"
	TFluxBreak  = "flux.break"
	TReglages   = "reglages"

	TTunnel          = "tunnel"
	TTechniciens     = "techniciens"
	TFichierPreparer = "fichier.preparer"

	TProfils         = "profils"
	TProfilActiver   = "profil.activer"
	TProfilConfirmer = "profil.confirmer"
	TClesSSH         = "cles_ssh"

	TOutilLancer  = "outil.lancer"
	TOutilArreter = "outil.arreter"
)

// Stream types (OuvrirFlux.Type).
const (
	TypeConsole = "console" // console port of the box
	TypeShell   = "shell"   // pseudo-terminal under the agent's account
	TypeTCP     = "tcp"     // TCP connection to Cible (CibleValide)
	// TypeWeb: screen of a browser of the box opened on Cible (CibleWeb), in
	// RFB; Cols and Lignes give its size in pixels.
	TypeWeb = "web"
)

// CibleSSH is the target of a tcp stream to the box's sshd (SSH jump).
const CibleSSH = "127.0.0.1:22"

// CibleAdresse returns the target of a tcp stream to a device, in the
// canonical form that CibleValide accepts: "192.0.2.10:22",
// "[2001:db8::10]:22"; an IPv4-mapped address is returned as IPv4.
func CibleAdresse(a netip.Addr, port uint16) string {
	return netip.AddrPortFrom(a.Unmap(), port).String()
}

// AdressePrivee says whether a is a private address (RFC 1918 for IPv4,
// ULA fc00::/7 for IPv6), without a zone, never an IPv4-mapped address:
// the rule of the SSH addresses an admin declares on the hub.
func AdressePrivee(a netip.Addr) bool {
	return a.Zone() == "" && !a.Is4In6() && a.IsPrivate()
}

// AdresseJoignable says whether a box may be asked to reach a: any unicast
// address, private or public, the box's routing deciding where it goes.
// Excluded, because they designate the box itself or no single host:
// loopback, link-local (169.254.0.0/16, metadata services included, and
// fe80::/10), multicast, broadcast, the unspecified address, a zone, an
// IPv4-mapped address; nor an IPv6 address that translates to a refused
// IPv4 one (IPv4-compatible ::/96, NAT64 64:ff9b::/96, 6to4 2002::/16).
// Single rule for the hub (web screen) and the agent (CibleValide,
// CibleWeb), which also refuses its own addresses.
func AdresseJoignable(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" || a.Is4In6() || !a.IsGlobalUnicast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return false
	}
	if v4, ok := ipv4Embarquee(a); ok {
		return AdresseJoignable(v4)
	}
	return true
}

var (
	prefixeCompatible = netip.MustParsePrefix("::/96")
	prefixeNAT64      = netip.MustParsePrefix("64:ff9b::/96")
	prefixe6to4       = netip.MustParsePrefix("2002::/16")
)

// ipv4Embarquee returns the IPv4 address an IPv6 address a translates to,
// if any.
func ipv4Embarquee(a netip.Addr) (netip.Addr, bool) {
	b := a.As16()
	switch {
	case prefixeCompatible.Contains(a), prefixeNAT64.Contains(a):
		return netip.AddrFrom4([4]byte(b[12:16])), true
	case prefixe6to4.Contains(a):
		return netip.AddrFrom4([4]byte(b[2:6])), true
	}
	return netip.Addr{}, false
}

// CibleValide says whether c can be the target of a tcp stream: CibleSSH,
// or a literal address (agent 0.7.0) in the form of CibleAdresse,
// AdresseJoignable, port 1 to 65535. No name is allowed: nothing is
// resolved.
func CibleValide(c string) bool {
	if c == CibleSSH {
		return true
	}
	ap, err := netip.ParseAddrPort(c)
	if err != nil {
		return false
	}
	a := ap.Addr()
	// The canonical form rules out leading zeros, mapped IPv4 and blanks.
	return AdresseJoignable(a) && ap.Port() != 0 && CibleAdresse(a, ap.Port()) == c
}

// Message is the envelope of every text message.
type Message struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Nouveau builds a message of type t carrying v serialized as JSON.
// A nil v gives a message without data.
func Nouveau(t string, v any) (Message, error) {
	m := Message{Type: t}
	if v == nil {
		return m, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return Message{}, err
	}
	m.Data = b
	return m, nil
}

// Lire decodes the message's data into v.
func (m Message) Lire(v any) error {
	if len(m.Data) == 0 {
		return errors.New("agentproto: message " + m.Type + " sans données")
	}
	return json.Unmarshal(m.Data, v)
}

// NormaliserCode puts a pairing code in upper case, without spaces or dashes.
func NormaliserCode(code string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n', '-':
			return -1
		}
		return r
	}, strings.ToUpper(code))
}

// Flux is a stream opened on a box: terminal (console, shell) or tcp
// connection.
type Flux interface {
	io.ReadWriteCloser
	Taille(cols, lignes int) error
	Break() error
}

// DemandeAppairage is the body of POST /api/v1/pairing.
type DemandeAppairage struct {
	Code          string `json:"code"`
	NomHote       string `json:"nom_hote"`
	CleWGPublique string `json:"cle_wg_publique"`
	VersionAgent  string `json:"version_agent"`
	Arch          string `json:"arch"`
	// Mode is ModeLite for a lite agent; absent: full agent.
	Mode string `json:"mode,omitempty"`
}

// ReponseAppairage is the 200 response of POST /api/v1/pairing.
type ReponseAppairage struct {
	BoitierID    int64     `json:"boitier_id"`
	Nom          string    `json:"nom"`
	JetonAgent   string    `json:"jeton_agent"`
	IPTunnel     string    `json:"ip_tunnel"`
	ReseauTunnel string    `json:"reseau_tunnel"`
	URLAgent     string    `json:"url_agent"`
	URLSecours   string    `json:"url_secours"` // public URL, if the tunnel does not come up
	WireGuard    *ConfigWG `json:"wireguard"`   // null if the hub has no tunnel
}

// ConfigWG is the hub's WireGuard configuration handed to the box.
type ConfigWG struct {
	ClePublique   string   `json:"cle_publique"`
	PointAcces    string   `json:"point_acces"`
	Port          int      `json:"port"`
	IPsAutorisees []string `json:"ips_autorisees"`
}

// Bonjour is the box's first message after connecting.
type Bonjour struct {
	VersionProto int    `json:"version_proto"`
	VersionAgent string `json:"version_agent"`
	NomHote      string `json:"nom_hote"`
	// Arch is the architecture of the agent package (amd64, arm64, armhf),
	// since agent 0.5.0; absent before, the hub takes it from the pairing
	// journal.
	Arch string `json:"arch,omitempty"`
	Etat Etat   `json:"etat"`
	// Mode is ModeLite for a lite agent; absent: full agent.
	Mode string `json:"mode,omitempty"`
	// Capabilities lists what a lite agent serves on its host (CapShell,
	// CapTCP, CapToolPing…); absent from a full agent.
	Capabilities []string `json:"capabilities,omitempty"`
}

// Etat is the complete state of the box, sent in bonjour then as etat.
type Etat struct {
	Ports       []Port       `json:"ports"`
	Reseau      Reseau       `json:"reseau"`
	Equipements []Equipement `json:"equipements"`
	// Tunnel is absent as long as the box has not received a configuration.
	Tunnel *EtatTunnel `json:"tunnel,omitempty"`
	// Fichiers lists the files of the local cache, served or not.
	Fichiers []FichierLocal `json:"fichiers,omitempty"`
	// Profil is the state of the active or trial network profile.
	Profil *ProfilEtat `json:"profil,omitempty"`
	// Wifi is the state of the management Wi‑Fi.
	Wifi *EtatWifi `json:"wifi,omitempty"`
	// Reglages says whether the last settings received are applied.
	Reglages *EtatReglages `json:"reglages,omitempty"`
}

// EtatTunnel is the state of the WireGuard tunnel as seen from the box.
type EtatTunnel struct {
	Actif     bool   `json:"actif"`
	Handshake int64  `json:"handshake"` // last handshake, 0 if none
	Cause     string `json:"cause"`     // "" | "udp_bloque" | "noyau" | "config"
}

// FichierLocal is a file cached on the box.
type FichierLocal struct {
	ID     int64  `json:"id"`
	Nom    string `json:"nom"`
	Taille int64  `json:"taille"`
	SHA512 string `json:"sha512"`
	Jusqua int64  `json:"jusqua"` // end of the service window
}

// Port is a console port of the box.
type Port struct {
	ID         string `json:"id"` // "console1", "console2"…
	Nom        string `json:"nom"`
	Adaptateur bool   `json:"adaptateur"`
	Repond     bool   `json:"repond"`
	Vitesse    int    `json:"vitesse"`
	Serie      string `json:"serie"` // serial number of the plugged-in device
	// VitesseAuto: Vitesse was detected, not forced.
	VitesseAuto bool `json:"vitesse_auto,omitempty"`
	// Hostname: host name read from the device's prompt during the probe
	// (agent 0.7.0); absent as long as no name has been read.
	Hostname string `json:"hostname,omitempty"`
}

// Reseau is the box's network on the client side.
type Reseau struct {
	Profil     string   `json:"profil"`
	Adresses   []string `json:"adresses"`
	Passerelle string   `json:"passerelle"`
	// Voisin is the first of Voisins, kept for a milestone 2 hub.
	Voisin  *Voisin  `json:"voisin"`
	Voisins []Voisin `json:"voisins,omitempty"`
	// Interfaces lists the box's interfaces except loopback; absent from an
	// earlier agent.
	Interfaces []InterfaceReseau `json:"interfaces,omitempty"`
	// DNS lists the DNS servers that the box's DNS tool accepts; absent from
	// an earlier agent.
	DNS []string `json:"dns,omitempty"`
}

// InterfaceReseau is a network interface of the box.
type InterfaceReseau struct {
	Nom      string   `json:"nom"`
	Type     string   `json:"type"` // "ethernet" | "wifi" | "vlan" | "wireguard" | "bridge" | "autre"
	Etat     string   `json:"etat"` // "up" (active, link present) | "down"
	Adresses []string `json:"adresses,omitempty"`
}

// Voisin is the device seen over CDP or LLDP on the box's network port.
type Voisin struct {
	Nom       string `json:"nom"`
	Port      string `json:"port"`
	Protocole string `json:"protocole"`
	Adresse   string `json:"adresse,omitempty"`   // announced management address
	Modele    string `json:"modele,omitempty"`    // platform (CDP) or description (LLDP)
	Capacites string `json:"capacites,omitempty"` // "bridge,router"…
	Vu        int64  `json:"vu,omitempty"`        // last announcement received
}

// Equipement is a device spotted by the box.
type Equipement struct {
	Serie          string   `json:"serie"`
	Nom            string   `json:"nom"`
	Modele         string   `json:"modele"`
	Version        string   `json:"version"`
	AdresseGestion string   `json:"adresse_gestion"`
	Source         string   `json:"source"`     // console | cdp | lldp | scan
	Connexions     []string `json:"connexions"` // "console:console1", "ssh:192.0.2.2"
}

// Bienvenue answers bonjour.
type Bienvenue struct {
	BoitierID int64  `json:"boitier_id"`
	Nom       string `json:"nom"`
	Heure     int64  `json:"heure"` // Unix seconds UTC
}

// OuvrirFlux requests the opening of a stream on a channel chosen by the hub.
type OuvrirFlux struct {
	Canal  uint32 `json:"canal"`
	Type   string `json:"type"` // TypeConsole | TypeShell | TypeTCP | TypeWeb
	Port   string `json:"port"` // console only
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
	// Cible: tcp stream only; CibleSSH, or since agent 0.7.0 the address of
	// a device (CibleAdresse, CibleValide). Web stream (agent 1.1.0): the
	// address of the page (CibleWeb).
	Cible string `json:"cible,omitempty"`
}

// FluxTaille changes the terminal size of a stream.
type FluxTaille struct {
	Canal  uint32 `json:"canal"`
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
}

// FluxCanal designates a stream (flux.ouvert, flux.fermer, flux.break).
type FluxCanal struct {
	Canal uint32 `json:"canal"`
}

// FluxFerme signals the closing of a stream by the box, or its refusal.
type FluxFerme struct {
	Canal  uint32 `json:"canal"`
	Raison string `json:"raison"`
}

// RaisonFinFlux is the reason for a stream that ended normally on the box
// side (shell exited, tcp connection closed).
const RaisonFinFlux = "fin du flux"

// Reglages are the global settings pushed by the hub.
type Reglages struct {
	Version         int64    `json:"version"`
	WifiNom         string   `json:"wifi_nom"`
	WifiMotDePasse  string   `json:"wifi_mot_de_passe"`
	SSHMotDePasse   bool     `json:"ssh_mot_de_passe"`
	WebReseauClient string   `json:"web_reseau_client"`
	MajAgent        string   `json:"maj_agent"`
	Fuseau          string   `json:"fuseau"`
	NTP             string   `json:"ntp"`
	DNSSecours      []string `json:"dns_secours"`
	// WifiDesactive turns off the management Wi‑Fi of this box (global
	// setting or box override). Absent: enabled.
	WifiDesactive bool `json:"wifi_desactive,omitempty"`
	// CleDelai: minutes during which a session opened with a security key
	// lasts after the key is removed; 0: the key must stay plugged in.
	CleDelai int `json:"cle_delai,omitempty"`
}

// ReglagesOK acknowledges the settings applied.
type ReglagesOK struct {
	Version int64 `json:"version"`
}

// Erreur signals an error on the box side.
type Erreur struct {
	Ref     string `json:"ref"`
	Message string `json:"message"`
}

// RefScriptsReseau: Ref of an Erreur signalling that the tunnel is not
// closed to scripts on this box (kernel without RestrictNetworkInterfaces).
const RefScriptsReseau = "scripts.reseau"

// Tunnel is the tunnel configuration handed to the box, at connection or
// at each change (renumbering).
type Tunnel struct {
	Version    int64    `json:"version"`
	IP         string   `json:"ip"`
	Reseau     string   `json:"reseau"`
	WireGuard  ConfigWG `json:"wireguard"`
	URLAgent   string   `json:"url_agent"`   // /agent/v1 inside the tunnel
	URLSecours string   `json:"url_secours"` // /agent/v1 through the public URL
}

// TunnelOK acknowledges an applied tunnel configuration.
type TunnelOK struct {
	Version int64  `json:"version"`
	IP      string `json:"ip"`
}

// Techniciens is the list of technicians allowed on the box.
type Techniciens struct {
	Version int64        `json:"version"`
	Liste   []Technicien `json:"liste"`
	// Enveloppe: each Empreinte is pin.Envelopper(box key, argon2 hash); Cle
	// carries that key (base64), which the box keeps outside the list (E1 of
	// the v1 audit). Absent: shared hashes, like a 0.7 hub.
	Enveloppe bool   `json:"enveloppe,omitempty"`
	Cle       string `json:"cle,omitempty"`
	// RP: name of the hub for which the technicians' security keys were
	// registered; absent if the hub does not manage any.
	RP string `json:"rp,omitempty"`
}

// CleSecurite is a technician's security key: the identifier of its
// credential and its public key (COSE), in standard base64.
type CleSecurite struct {
	ID       string `json:"id"`
	Publique string `json:"publique"`
}

// Technicien is a user allowed on the box, with the hash of their PIN
// (standard base64), never the PIN itself.
type Technicien struct {
	UtilisateurID int64          `json:"utilisateur_id"`
	Identifiant   string         `json:"identifiant"`
	Nom           string         `json:"nom"`
	KDF           pin.Parametres `json:"kdf"`
	Empreinte     string         `json:"empreinte"`
	// Cles: their security keys; plugged into the box, one of them opens
	// technician mode without a PIN.
	Cles []CleSecurite `json:"cles,omitempty"`
}

// TechniciensOK acknowledges a list of technicians.
type TechniciensOK struct {
	Version int64 `json:"version"`
}

// ModeTechnicien signals an entry into, exit from or refusal of
// technician mode on the box.
type ModeTechnicien struct {
	UtilisateurID int64  `json:"utilisateur_id"` // 0 if the identifier is unknown
	Identifiant   string `json:"identifiant"`    // the one typed
	Nom           string `json:"nom"`
	Action        string `json:"action"`  // "entree" | "sortie" | "refus"
	Origine       string `json:"origine"` // "local" | "ssh" | "web"
	Quand         int64  `json:"quand"`
	// Moyen: "cle" for a security key; absent: PIN.
	Moyen string `json:"moyen,omitempty"`
}

// FichierPreparer asks the box to download a file and serve it until
// Jusqua.
type FichierPreparer struct {
	ID     int64  `json:"id"`
	Nom    string `json:"nom"`
	Taille int64  `json:"taille"`
	SHA512 string `json:"sha512"`
	MD5    string `json:"md5"`
	Jusqua int64  `json:"jusqua"`
}

// FichierPret signals a file downloaded, verified and served.
type FichierPret struct {
	ID  int64  `json:"id"`
	Nom string `json:"nom"`
}

// FichierErreur signals the failure of a preparation: "place
// insuffisante", "empreinte", "telechargement"…
type FichierErreur struct {
	ID     int64  `json:"id"`
	Raison string `json:"raison"`
}

// Profils is the list of network profiles of a box (those of the box and
// the templates of its site), sent by the hub at connection and at each
// change.
type Profils struct {
	Version int64    `json:"version"`
	Liste   []Profil `json:"liste"`
	Prevu   string   `json:"prevu"` // profile to activate on arrival, "" if none
}

// ProfilsOK acknowledges a list of profiles.
type ProfilsOK struct {
	Version int64 `json:"version"`
}

// Profil is a network profile of the box (specification §5.1). It also
// carries, as profil.local, a profile modified on the box; Version is
// then the one it replaces.
type Profil struct {
	Nom        string            `json:"nom"`
	Version    int64             `json:"version"`
	Interfaces []InterfaceProfil `json:"interfaces"`
	VLANs      []VLANProfil      `json:"vlans"`
	Routes     []Route           `json:"routes"`
	Passerelle *Passerelle       `json:"passerelle,omitempty"`
	DNS        []string          `json:"dns"`
}

// InterfaceProfil configures a physical interface.
type InterfaceProfil struct {
	Nom      string   `json:"nom"`
	Mode     string   `json:"mode"`     // "dhcp" | "fixe" | "aucun"
	Adresses []string `json:"adresses"` // CIDR, the first one is the primary
	MTU      int      `json:"mtu"`      // 0: default
	Vitesse  int      `json:"vitesse"`  // 0 = auto, 10 | 100 | 1000
	Duplex   string   `json:"duplex"`   // "" | "half" | "full"
}

// VLANProfil configures a VLAN carried by an interface.
type VLANProfil struct {
	ID       int      `json:"id"`
	Parent   string   `json:"parent"`
	Mode     string   `json:"mode"` // like InterfaceProfil.Mode
	Adresses []string `json:"adresses"`
	MTU      int      `json:"mtu"`
}

// Route is a static route.
type Route struct {
	Reseau    string `json:"reseau"` // CIDR
	Via       string `json:"via"`
	Interface string `json:"interface"`
}

// Passerelle is the profile's default gateway.
type Passerelle struct {
	Adresse   string `json:"adresse"`
	Interface string `json:"interface"`
}

// ProfilActiver requests the activation of a profile, with automatic
// rollback to the previous one if it is not confirmed within 90 s.
type ProfilActiver struct {
	Nom          string `json:"nom"`
	Confirmation string `json:"confirmation"` // "hub" | "locale"
	Demande      int64  `json:"demande"`      // time of the request, Unix seconds
}

// ProfilConfirmer confirms a trial profile, designated by its request.
type ProfilConfirmer struct {
	Nom     string `json:"nom"`
	Demande int64  `json:"demande"`
}

// ProfilEtat is the state of the box's profile, reported as profil.etat
// and in etat.profil.
type ProfilEtat struct {
	Nom       string `json:"nom"`
	Etat      string `json:"etat"` // "actif" | "essai" | "retour" | "echec"
	Raison    string `json:"raison"`
	Depuis    int64  `json:"depuis"`
	Precedent string `json:"precedent"`
}

// ClesSSH is the list of SSH keys allowed on the box: those of the active
// users who see its site.
type ClesSSH struct {
	Version int64    `json:"version"`
	Cles    []CleSSH `json:"cles"`
}

// CleSSH is a public key and its owner.
type CleSSH struct {
	UtilisateurID int64  `json:"utilisateur_id"`
	Identifiant   string `json:"identifiant"`
	Nom           string `json:"nom"`
	Ligne         string `json:"ligne"`     // "ssh-ed25519 AAAA…", without options or comment
	Empreinte     string `json:"empreinte"` // "SHA256:…"
}

// ClesSSHOK acknowledges a list of keys.
type ClesSSHOK struct {
	Version int64 `json:"version"`
}

// SSHConnexion signals an SSH connection to the box, in the name of the
// owner of the key used.
type SSHConnexion struct {
	UtilisateurID int64  `json:"utilisateur_id"` // 0: password or unknown key
	Empreinte     string `json:"empreinte"`
	Origine       string `json:"origine"` // source IP
	Action        string `json:"action"`  // "entree" | "sortie"
	Quand         int64  `json:"quand"`
}

// EtatWifi is the state of the management Wi‑Fi.
type EtatWifi struct {
	SSID    string `json:"ssid"`
	Source  string `json:"source"` // "local" (before attachment) | "hub"
	Clients int    `json:"clients"`
	Actif   bool   `json:"actif"`
	// Desactive: deliberately turned off by the hub's settings.
	Desactive bool `json:"desactive,omitempty"`
}

// EtatReglages says whether the settings of this version are applied.
// Avertissement (code, AvertissementNTPAbsent) blocks nothing: the
// settings are applied.
type EtatReglages struct {
	Version       int64  `json:"version"`
	Applique      bool   `json:"applique"`
	Erreur        string `json:"erreur"`
	Avertissement string `json:"avertissement,omitempty"`
}

// RaisonMajRetrogradation starts the reason of a maj.etat refused by the
// agent's anti-rollback; the hub translates it.
const RaisonMajRetrogradation = "maj : version inférieure ou égale à celle installée"

// AvertissementNTPAbsent: systemd-timesyncd absent, the time is not set
// by the box; the rest of the settings is applied.
const AvertissementNTPAbsent = "ntp_absent"

// ErreurNTPAbsenteAncienne is the form of AvertissementNTPAbsent reported
// as an error by agents before 1.0.0.
const ErreurNTPAbsenteAncienne = "NTP : service absent"

// SessionLocale describes a console session opened on the box, dropped by
// POST /agent/v1/sessions ("meta" part; the asciicast v2 recording is the
// "cast" part).
type SessionLocale struct {
	Port          string `json:"port"`
	UtilisateurID int64  `json:"utilisateur_id"`
	Identifiant   string `json:"identifiant"`
	Debut         int64  `json:"debut"`
	Fin           int64  `json:"fin"`
	Octets        int64  `json:"octets"`
}

// Tools started from the hub (OutilLancer.Type, ResultatOutil.Type).
const (
	OutilCapture    = "capture"
	OutilScan       = "scan"
	OutilPing       = "ping"
	OutilTraceroute = "traceroute"
	OutilDNS        = "dns"
)

// Drop of a capture by the box (POST /agent/v1/captures).
const (
	// TailleMaxCapture bounds the body of a drop: 200 MiB.
	TailleMaxCapture = 200 << 20
	// EnteteSHA256 carries the SHA-256 fingerprint of the body, in hexadecimal.
	EnteteSHA256 = "X-Relais-SHA256"
)

// OutilLancer asks the box to start a tool, with the same validations and
// limits as from the box. Params depends on the type: capture (interface,
// filtre, duree in seconds, taille_max in bytes), scan (profil, cible),
// ping (cible, nombre), traceroute (cible), dns (nom, serveur).
type OutilLancer struct {
	ID            string            `json:"id"` // chosen by the hub
	Type          string            `json:"type"`
	Params        map[string]string `json:"params"`
	UtilisateurID int64             `json:"utilisateur_id"`
}

// OutilArreter requests that a running tool be stopped.
type OutilArreter struct {
	ID string `json:"id"`
}

// OutilLigne is an output line of a tool, as it comes.
type OutilLigne struct {
	ID    string `json:"id"`
	Ligne string `json:"ligne"`
}

// OutilFin signals the end of a tool. Erreur alone: request refused before
// any start. Capture: the file was dropped by
// POST /agent/v1/captures?outil=<id> before this message.
type OutilFin struct {
	ID       string         `json:"id"`
	Resultat *ResultatOutil `json:"resultat,omitempty"`
	Capture  bool           `json:"capture,omitempty"`
	Erreur   string         `json:"erreur,omitempty"`
}

// ResultatOutil is the result of a finished tool.
type ResultatOutil struct {
	Type   string     `json:"type"`
	Debut  int64      `json:"debut"`
	Fin    int64      `json:"fin"`
	Lignes []string   `json:"lignes,omitempty"` // only the last ones (see docs/protocole-agent.md)
	Hotes  []HoteScan `json:"hotes,omitempty"`  // scan
	Erreur string     `json:"erreur,omitempty"` // tool started then failed
}

// HoteScan is a host found by a scan.
type HoteScan struct {
	IP        string `json:"ip"`
	MAC       string `json:"mac,omitempty"`
	Fabricant string `json:"fabricant,omitempty"`
	Nom       string `json:"nom,omitempty"`
	Ports     []int  `json:"ports,omitempty"`
	Banniere  string `json:"banniere,omitempty"`
	// Description (agent 1.2.0): name announced over mDNS, often the model.
	Description string `json:"description,omitempty"`
	// Genre (agent 1.3.0): "camera" or "reseau" when the box has recognised
	// it from its responses.
	Genre string `json:"genre,omitempty"`
}

// Devices and prepared operations (milestone 6). Reference:
// docs/protocole-agent.md, § 17; structured lines: docs/en/scripts.md.
const (
	// box → hub
	TExecutionDonnees  = "execution.donnees"
	TFichierDepose     = "fichier.depose"
	TOperationDemarrer = "operation.demarrer"

	// hub → box
	TOperation        = "operation"
	TOperationAnnuler = "operation.annuler"
)

// OrigineClient: execution of a prepared operation, started by the
// client on the box's local web page (ExecutionLancer.Origine).
const OrigineClient = "client"

// DonneesOctetsMax bounds the lines of an execution.donnees message (sum
// of keys and values): the agent splits beyond it, below the maximum size
// of a message received by the hub.
const DonneesOctetsMax = 192 << 10

// ExecutionDonnees carries the structured lines ("@equipement …") of an
// execution, removed from its readable output and masked like it. Sent at
// the end of the execution, before execution.fin (and before
// execution.locale), in one or more parts numbered from 1; Derniere marks
// the last one, which carries Ignorees: malformed lines or lines beyond
// lignes.ParExecutionMax. An execution without structured lines sends
// nothing.
type ExecutionDonnees struct {
	ID       string         `json:"id"`
	Partie   int            `json:"partie"`
	Derniere bool           `json:"derniere"`
	Ignorees int            `json:"ignorees,omitempty"`
	Lignes   []lignes.Ligne `json:"lignes"`
}

// FichierDepose announces a file written by a device into the box's TFTP
// drop folder (Origine: address of the device); the box then uploads it
// through POST /agent/v1/depots?origine=tftp (EnteteNom, EnteteSHA256),
// then renames it to .envoye.
type FichierDepose struct {
	Nom     string `json:"nom"`
	Taille  int64  `json:"taille"`
	SHA256  string `json:"sha256"`
	Origine string `json:"origine"`
	Quand   int64  `json:"quand"`
	// Execution: the one whose window admitted the drop (agent 1.0.0 and
	// later); empty: drop from an older agent, which nothing was expecting.
	Execution string `json:"execution,omitempty"`
}

// Typed drops (POST /agent/v1/depots): relais_deposer --type sets
// EnteteTypeDepot; a reported TFTP drop carries ParamOrigineDepot=
// OrigineDepotTFTP and, since agent 1.0.0, ParamExecutionDepot: the
// execution that was expecting it.
const (
	EnteteTypeDepot     = "X-Relais-Type"
	ParamOrigineDepot   = "origine"
	OrigineDepotTFTP    = "tftp"
	ParamExecutionDepot = "execution"

	TypeDepotRunning = "running"
	TypeDepotStartup = "startup"
	TypeDepotAutre   = "autre"
)

// TypeDepotValide says whether t is a drop type (configuration).
func TypeDepotValide(t string) bool {
	return t == TypeDepotRunning || t == TypeDepotStartup || t == TypeDepotAutre
}

// Operation is an operation prepared on the hub and kept on the box until
// Jusqua (Unix): the client starts it with a button. Never any secret:
// the credentials leave the hub at start (OperationDemarrer, then
// execution.lancer with origin OrigineClient). Fichiers: prepared as by
// fichier.preparer, served until Jusqua. Etapes: those of the manifest,
// shown as indicator lights.
type Operation struct {
	ID        int64             `json:"id"`
	Titre     string            `json:"titre"`
	Script    ScriptPublie      `json:"script"`
	Params    map[string]string `json:"params"`
	Connexion string            `json:"connexion"`
	Fichiers  []FichierPreparer `json:"fichiers"`
	Jusqua    int64             `json:"jusqua"`
	Etapes    []string          `json:"etapes"`
}

// OperationAnnuler removes an operation from the box.
type OperationAnnuler struct {
	ID int64 `json:"id"`
}

// OperationDemarrer: the client pressed "Démarrer" (box → hub). The hub
// checks the operation (for this box, neither expired nor cancelled) and
// answers with execution.lancer, secrets included.
type OperationDemarrer struct {
	ID int64 `json:"id"`
}
