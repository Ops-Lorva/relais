// Package agentproto décrit le protocole entre le hub et les boîtiers :
// messages de contrôle JSON en trames texte, flux de terminal en trames
// binaires multiplexées par canal. Référence : docs/protocole-agent.md.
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

// VersionProto est la version du protocole annoncée dans bonjour.
const VersionProto = 1

// Types des messages texte.
const (
	// boîtier → hub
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

	// hub → boîtier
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

// Types de flux (OuvrirFlux.Type).
const (
	TypeConsole = "console" // port console du boîtier
	TypeShell   = "shell"   // pseudo-terminal sous le compte de l'agent
	TypeTCP     = "tcp"     // connexion TCP vers Cible (CibleValide)
	// TypeWeb : écran d'un navigateur du boîtier ouvert sur Cible
	// (CibleWeb), en RFB ; Cols et Lignes en donnent la taille en pixels.
	TypeWeb = "web"
)

// CibleSSH est la cible d'un flux tcp vers le sshd du boîtier (rebond SSH).
const CibleSSH = "127.0.0.1:22"

// CibleAdresse rend la cible d'un flux tcp vers un équipement, sous la
// forme canonique que CibleValide accepte : « 192.0.2.10:22 »,
// « [2001:db8::10]:22 » ; une adresse IPv4 mappée est rendue en IPv4.
func CibleAdresse(a netip.Addr, port uint16) string {
	return netip.AddrPortFrom(a.Unmap(), port).String()
}

// AdressePrivee dit si a peut être l'adresse d'un équipement joint par
// un boîtier : privée (RFC 1918 en IPv4, ULA fc00::/7 en IPv6), sans zone,
// jamais une IPv4 mappée. Internet, boucle locale, lien local et
// multidiffusion sont exclus : un boîtier ne relaie que vers le réseau du
// client. Règle unique du hub (déclaration) et de l'agent (CibleValide).
func AdressePrivee(a netip.Addr) bool {
	return a.Zone() == "" && !a.Is4In6() && a.IsPrivate()
}

// CibleValide dit si c peut être la cible d'un flux tcp : CibleSSH, ou
// l'adresse d'un équipement (agent 0.7.0) sous la forme de CibleAdresse,
// AdressePrivee, port 1 à 65535. Aucun nom n'est admis : rien n'est
// résolu.
func CibleValide(c string) bool {
	if c == CibleSSH {
		return true
	}
	ap, err := netip.ParseAddrPort(c)
	if err != nil {
		return false
	}
	a := ap.Addr()
	// La forme canonique écarte zéros de tête, IPv4 mappée et blancs.
	return AdressePrivee(a) && ap.Port() != 0 && CibleAdresse(a, ap.Port()) == c
}

// Message est l'enveloppe de tout message texte.
type Message struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Nouveau construit un message de type t portant v sérialisé en JSON.
// v nil donne un message sans données.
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

// Lire décode les données du message dans v.
func (m Message) Lire(v any) error {
	if len(m.Data) == 0 {
		return errors.New("agentproto: message " + m.Type + " sans données")
	}
	return json.Unmarshal(m.Data, v)
}

// NormaliserCode met un code d'appairage en majuscules, sans espaces ni tirets.
func NormaliserCode(code string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n', '-':
			return -1
		}
		return r
	}, strings.ToUpper(code))
}

// Flux est un flux ouvert sur un boîtier : terminal (console, shell) ou
// connexion tcp.
type Flux interface {
	io.ReadWriteCloser
	Taille(cols, lignes int) error
	Break() error
}

// DemandeAppairage est le corps de POST /api/v1/pairing.
type DemandeAppairage struct {
	Code          string `json:"code"`
	NomHote       string `json:"nom_hote"`
	CleWGPublique string `json:"cle_wg_publique"`
	VersionAgent  string `json:"version_agent"`
	Arch          string `json:"arch"`
}

// ReponseAppairage est la réponse 200 de POST /api/v1/pairing.
type ReponseAppairage struct {
	BoitierID    int64     `json:"boitier_id"`
	Nom          string    `json:"nom"`
	JetonAgent   string    `json:"jeton_agent"`
	IPTunnel     string    `json:"ip_tunnel"`
	ReseauTunnel string    `json:"reseau_tunnel"`
	URLAgent     string    `json:"url_agent"`
	URLSecours   string    `json:"url_secours"` // URL publique, si le tunnel ne monte pas
	WireGuard    *ConfigWG `json:"wireguard"`   // null si le hub n'a pas de tunnel
}

// ConfigWG est la configuration WireGuard du hub remise au boîtier.
type ConfigWG struct {
	ClePublique   string   `json:"cle_publique"`
	PointAcces    string   `json:"point_acces"`
	Port          int      `json:"port"`
	IPsAutorisees []string `json:"ips_autorisees"`
}

// Bonjour est le premier message du boîtier après connexion.
type Bonjour struct {
	VersionProto int    `json:"version_proto"`
	VersionAgent string `json:"version_agent"`
	NomHote      string `json:"nom_hote"`
	// Arch est l'architecture du paquet de l'agent (amd64, arm64, armhf),
	// depuis l'agent 0.5.0 ; absente avant, le hub la tire du journal
	// d'appairage.
	Arch string `json:"arch,omitempty"`
	Etat Etat   `json:"etat"`
}

// Etat est l'état complet du boîtier, envoyé dans bonjour puis en etat.
type Etat struct {
	Ports       []Port       `json:"ports"`
	Reseau      Reseau       `json:"reseau"`
	Equipements []Equipement `json:"equipements"`
	// Tunnel est absent tant que le boîtier n'a pas reçu de configuration.
	Tunnel *EtatTunnel `json:"tunnel,omitempty"`
	// Fichiers liste les fichiers du cache local, servis ou non.
	Fichiers []FichierLocal `json:"fichiers,omitempty"`
	// Profil est l'état du profil réseau actif ou en essai.
	Profil *ProfilEtat `json:"profil,omitempty"`
	// Wifi est l'état du Wi‑Fi de gestion.
	Wifi *EtatWifi `json:"wifi,omitempty"`
	// Reglages dit si les derniers réglages reçus sont appliqués.
	Reglages *EtatReglages `json:"reglages,omitempty"`
}

// EtatTunnel est l'état du tunnel WireGuard vu du boîtier.
type EtatTunnel struct {
	Actif     bool   `json:"actif"`
	Handshake int64  `json:"handshake"` // dernier handshake, 0 si aucun
	Cause     string `json:"cause"`     // "" | "udp_bloque" | "noyau" | "config"
}

// FichierLocal est un fichier en cache sur le boîtier.
type FichierLocal struct {
	ID     int64  `json:"id"`
	Nom    string `json:"nom"`
	Taille int64  `json:"taille"`
	SHA512 string `json:"sha512"`
	Jusqua int64  `json:"jusqua"` // fin de la fenêtre de service
}

// Port est un port console du boîtier.
type Port struct {
	ID         string `json:"id"` // "console1", "console2"…
	Nom        string `json:"nom"`
	Adaptateur bool   `json:"adaptateur"`
	Repond     bool   `json:"repond"`
	Vitesse    int    `json:"vitesse"`
	Serie      string `json:"serie"` // numéro de série de l'équipement branché
	// VitesseAuto : Vitesse a été détectée, pas imposée.
	VitesseAuto bool `json:"vitesse_auto,omitempty"`
	// Hostname : nom d'hôte lu sur l'invite de l'équipement pendant la
	// sonde (agent 0.7.0) ; absent tant qu'aucun nom n'a été lu.
	Hostname string `json:"hostname,omitempty"`
}

// Reseau est le réseau du boîtier côté client.
type Reseau struct {
	Profil     string   `json:"profil"`
	Adresses   []string `json:"adresses"`
	Passerelle string   `json:"passerelle"`
	// Voisin est le premier de Voisins, gardé pour un hub du jalon 2.
	Voisin  *Voisin  `json:"voisin"`
	Voisins []Voisin `json:"voisins,omitempty"`
	// Interfaces liste les interfaces du boîtier hors boucle locale ;
	// absent d'un agent antérieur.
	Interfaces []InterfaceReseau `json:"interfaces,omitempty"`
	// DNS liste les serveurs DNS que l'outil DNS du boîtier accepte ;
	// absent d'un agent antérieur.
	DNS []string `json:"dns,omitempty"`
}

// InterfaceReseau est une interface réseau du boîtier.
type InterfaceReseau struct {
	Nom      string   `json:"nom"`
	Type     string   `json:"type"` // "ethernet" | "wifi" | "vlan" | "wireguard" | "bridge" | "autre"
	Etat     string   `json:"etat"` // "up" (active, lien présent) | "down"
	Adresses []string `json:"adresses,omitempty"`
}

// Voisin est l'équipement vu en CDP ou LLDP sur le port réseau du boîtier.
type Voisin struct {
	Nom       string `json:"nom"`
	Port      string `json:"port"`
	Protocole string `json:"protocole"`
	Adresse   string `json:"adresse,omitempty"`   // adresse de gestion annoncée
	Modele    string `json:"modele,omitempty"`    // plateforme (CDP) ou description (LLDP)
	Capacites string `json:"capacites,omitempty"` // "bridge,router"…
	Vu        int64  `json:"vu,omitempty"`        // dernière annonce reçue
}

// Equipement est un équipement repéré par le boîtier.
type Equipement struct {
	Serie          string   `json:"serie"`
	Nom            string   `json:"nom"`
	Modele         string   `json:"modele"`
	Version        string   `json:"version"`
	AdresseGestion string   `json:"adresse_gestion"`
	Source         string   `json:"source"`     // console | cdp | lldp | scan
	Connexions     []string `json:"connexions"` // "console:console1", "ssh:192.0.2.2"
}

// Bienvenue répond à bonjour.
type Bienvenue struct {
	BoitierID int64  `json:"boitier_id"`
	Nom       string `json:"nom"`
	Heure     int64  `json:"heure"` // secondes Unix UTC
}

// OuvrirFlux demande l'ouverture d'un flux sur un canal choisi par le hub.
type OuvrirFlux struct {
	Canal  uint32 `json:"canal"`
	Type   string `json:"type"` // TypeConsole | TypeShell | TypeTCP | TypeWeb
	Port   string `json:"port"` // console seulement
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
	// Cible : flux tcp seulement ; CibleSSH, ou depuis l'agent 0.7.0
	// l'adresse d'un équipement (CibleAdresse, CibleValide). Flux web
	// (agent 1.1.0) : l'adresse de la page (CibleWeb).
	Cible string `json:"cible,omitempty"`
}

// FluxTaille change la taille du terminal d'un flux.
type FluxTaille struct {
	Canal  uint32 `json:"canal"`
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
}

// FluxCanal désigne un flux (flux.ouvert, flux.fermer, flux.break).
type FluxCanal struct {
	Canal uint32 `json:"canal"`
}

// FluxFerme signale la fermeture d'un flux par le boîtier, ou son refus.
type FluxFerme struct {
	Canal  uint32 `json:"canal"`
	Raison string `json:"raison"`
}

// RaisonFinFlux est la raison d'un flux fini normalement côté boîtier
// (shell quitté, connexion tcp close).
const RaisonFinFlux = "fin du flux"

// Reglages sont les réglages globaux poussés par le hub.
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
	// WifiDesactive coupe le Wi‑Fi de gestion de ce boîtier (réglage
	// global ou surcharge du boîtier). Absent : activé.
	WifiDesactive bool `json:"wifi_desactive,omitempty"`
	// CleDelai : minutes pendant lesquelles une session ouverte par clé de
	// sécurité tient après le retrait de la clé ; 0 : la clé doit rester
	// branchée.
	CleDelai int `json:"cle_delai,omitempty"`
}

// ReglagesOK accuse réception des réglages appliqués.
type ReglagesOK struct {
	Version int64 `json:"version"`
}

// Erreur signale une erreur côté boîtier.
type Erreur struct {
	Ref     string `json:"ref"`
	Message string `json:"message"`
}

// RefScriptsReseau : Ref d'une Erreur qui signale que le tunnel n'est pas
// fermé aux scripts sur ce boîtier (noyau sans RestrictNetworkInterfaces).
const RefScriptsReseau = "scripts.reseau"

// Tunnel est la configuration du tunnel remise au boîtier, à la connexion
// ou à chaque changement (renumérotation).
type Tunnel struct {
	Version    int64    `json:"version"`
	IP         string   `json:"ip"`
	Reseau     string   `json:"reseau"`
	WireGuard  ConfigWG `json:"wireguard"`
	URLAgent   string   `json:"url_agent"`   // /agent/v1 dans le tunnel
	URLSecours string   `json:"url_secours"` // /agent/v1 par l'URL publique
}

// TunnelOK accuse réception d'une configuration de tunnel appliquée.
type TunnelOK struct {
	Version int64  `json:"version"`
	IP      string `json:"ip"`
}

// Techniciens est la liste des techniciens autorisés sur le boîtier.
type Techniciens struct {
	Version int64        `json:"version"`
	Liste   []Technicien `json:"liste"`
	// Enveloppe : chaque Empreinte est pin.Envelopper(clé du boîtier,
	// empreinte argon2) ; Cle porte cette clé (base64), que le boîtier
	// garde hors de la liste (E1 de l'audit v1). Absents : empreintes
	// communes, comme un hub 0.7.
	Enveloppe bool   `json:"enveloppe,omitempty"`
	Cle       string `json:"cle,omitempty"`
	// RP : nom du hub pour lequel les clés de sécurité des techniciens ont
	// été enregistrées ; absent si le hub n'en gère pas.
	RP string `json:"rp,omitempty"`
}

// CleSecurite est une clé de sécurité d'un technicien : l'identifiant de
// sa clé d'accès et sa clé publique (COSE), en base64 standard.
type CleSecurite struct {
	ID       string `json:"id"`
	Publique string `json:"publique"`
}

// Technicien est un utilisateur autorisé sur le boîtier, avec l'empreinte
// de son PIN (base64 standard), jamais le PIN lui-même.
type Technicien struct {
	UtilisateurID int64          `json:"utilisateur_id"`
	Identifiant   string         `json:"identifiant"`
	Nom           string         `json:"nom"`
	KDF           pin.Parametres `json:"kdf"`
	Empreinte     string         `json:"empreinte"`
	// Cles : ses clés de sécurité ; branchée sur le boîtier, l'une d'elles
	// ouvre le mode technicien sans PIN.
	Cles []CleSecurite `json:"cles,omitempty"`
}

// TechniciensOK accuse réception d'une liste de techniciens.
type TechniciensOK struct {
	Version int64 `json:"version"`
}

// ModeTechnicien signale une entrée, une sortie ou un refus du mode
// technicien sur le boîtier.
type ModeTechnicien struct {
	UtilisateurID int64  `json:"utilisateur_id"` // 0 si l'identifiant est inconnu
	Identifiant   string `json:"identifiant"`    // celui saisi
	Nom           string `json:"nom"`
	Action        string `json:"action"`  // "entree" | "sortie" | "refus"
	Origine       string `json:"origine"` // "local" | "ssh" | "web"
	Quand         int64  `json:"quand"`
	// Moyen : "cle" pour une clé de sécurité ; absent : PIN.
	Moyen string `json:"moyen,omitempty"`
}

// FichierPreparer demande au boîtier de télécharger un fichier et de le
// servir jusqu'à Jusqua.
type FichierPreparer struct {
	ID     int64  `json:"id"`
	Nom    string `json:"nom"`
	Taille int64  `json:"taille"`
	SHA512 string `json:"sha512"`
	MD5    string `json:"md5"`
	Jusqua int64  `json:"jusqua"`
}

// FichierPret signale un fichier téléchargé, vérifié et servi.
type FichierPret struct {
	ID  int64  `json:"id"`
	Nom string `json:"nom"`
}

// FichierErreur signale l'échec d'une préparation : "place insuffisante",
// "empreinte", "telechargement"…
type FichierErreur struct {
	ID     int64  `json:"id"`
	Raison string `json:"raison"`
}

// Profils est la liste des profils réseau d'un boîtier (ceux du boîtier et
// les modèles de son site), envoyée par le hub à la connexion et à chaque
// changement.
type Profils struct {
	Version int64    `json:"version"`
	Liste   []Profil `json:"liste"`
	Prevu   string   `json:"prevu"` // profil à activer à l'arrivée, "" si aucun
}

// ProfilsOK accuse réception d'une liste de profils.
type ProfilsOK struct {
	Version int64 `json:"version"`
}

// Profil est un profil réseau du boîtier (cahier §5.1). Il porte aussi,
// en profil.local, un profil modifié sur le boîtier ; Version est alors
// celle qu'il remplace.
type Profil struct {
	Nom        string            `json:"nom"`
	Version    int64             `json:"version"`
	Interfaces []InterfaceProfil `json:"interfaces"`
	VLANs      []VLANProfil      `json:"vlans"`
	Routes     []Route           `json:"routes"`
	Passerelle *Passerelle       `json:"passerelle,omitempty"`
	DNS        []string          `json:"dns"`
}

// InterfaceProfil règle une interface physique.
type InterfaceProfil struct {
	Nom      string   `json:"nom"`
	Mode     string   `json:"mode"`     // "dhcp" | "fixe" | "aucun"
	Adresses []string `json:"adresses"` // CIDR, la première est principale
	MTU      int      `json:"mtu"`      // 0 : par défaut
	Vitesse  int      `json:"vitesse"`  // 0 = auto, 10 | 100 | 1000
	Duplex   string   `json:"duplex"`   // "" | "half" | "full"
}

// VLANProfil règle un VLAN porté par une interface.
type VLANProfil struct {
	ID       int      `json:"id"`
	Parent   string   `json:"parent"`
	Mode     string   `json:"mode"` // comme InterfaceProfil.Mode
	Adresses []string `json:"adresses"`
	MTU      int      `json:"mtu"`
}

// Route est une route statique.
type Route struct {
	Reseau    string `json:"reseau"` // CIDR
	Via       string `json:"via"`
	Interface string `json:"interface"`
}

// Passerelle est la passerelle par défaut du profil.
type Passerelle struct {
	Adresse   string `json:"adresse"`
	Interface string `json:"interface"`
}

// ProfilActiver demande l'activation d'un profil, avec retour automatique
// au précédent s'il ne se confirme pas en 90 s.
type ProfilActiver struct {
	Nom          string `json:"nom"`
	Confirmation string `json:"confirmation"` // "hub" | "locale"
	Demande      int64  `json:"demande"`      // heure de la demande, secondes Unix
}

// ProfilConfirmer confirme un profil en essai, désigné par sa demande.
type ProfilConfirmer struct {
	Nom     string `json:"nom"`
	Demande int64  `json:"demande"`
}

// ProfilEtat est l'état du profil du boîtier, remonté en profil.etat et
// dans etat.profil.
type ProfilEtat struct {
	Nom       string `json:"nom"`
	Etat      string `json:"etat"` // "actif" | "essai" | "retour" | "echec"
	Raison    string `json:"raison"`
	Depuis    int64  `json:"depuis"`
	Precedent string `json:"precedent"`
}

// ClesSSH est la liste des clés SSH admises sur le boîtier : celles des
// utilisateurs actifs qui voient son site.
type ClesSSH struct {
	Version int64    `json:"version"`
	Cles    []CleSSH `json:"cles"`
}

// CleSSH est une clé publique et son propriétaire.
type CleSSH struct {
	UtilisateurID int64  `json:"utilisateur_id"`
	Identifiant   string `json:"identifiant"`
	Nom           string `json:"nom"`
	Ligne         string `json:"ligne"`     // "ssh-ed25519 AAAA…", sans options ni commentaire
	Empreinte     string `json:"empreinte"` // "SHA256:…"
}

// ClesSSHOK accuse réception d'une liste de clés.
type ClesSSHOK struct {
	Version int64 `json:"version"`
}

// SSHConnexion signale une connexion SSH au boîtier, au nom du
// propriétaire de la clé utilisée.
type SSHConnexion struct {
	UtilisateurID int64  `json:"utilisateur_id"` // 0 : mot de passe ou clé inconnue
	Empreinte     string `json:"empreinte"`
	Origine       string `json:"origine"` // IP source
	Action        string `json:"action"`  // "entree" | "sortie"
	Quand         int64  `json:"quand"`
}

// EtatWifi est l'état du Wi‑Fi de gestion.
type EtatWifi struct {
	SSID    string `json:"ssid"`
	Source  string `json:"source"` // "local" (avant rattachement) | "hub"
	Clients int    `json:"clients"`
	Actif   bool   `json:"actif"`
	// Desactive : coupé volontairement par les réglages du hub.
	Desactive bool `json:"desactive,omitempty"`
}

// EtatReglages dit si les réglages de cette version sont appliqués.
// Avertissement (code, AvertissementNTPAbsent) ne bloque rien : les
// réglages sont appliqués.
type EtatReglages struct {
	Version       int64  `json:"version"`
	Applique      bool   `json:"applique"`
	Erreur        string `json:"erreur"`
	Avertissement string `json:"avertissement,omitempty"`
}

// RaisonMajRetrogradation commence la raison d'un maj.etat refusé par
// l'anti-retour de l'agent ; le hub la traduit.
const RaisonMajRetrogradation = "maj : version inférieure ou égale à celle installée"

// AvertissementNTPAbsent : systemd-timesyncd absent, l'heure n'est pas
// réglée par le boîtier ; le reste des réglages est appliqué.
const AvertissementNTPAbsent = "ntp_absent"

// ErreurNTPAbsenteAncienne est la forme d'AvertissementNTPAbsent remontée
// en erreur par les agents d'avant la 1.0.0.
const ErreurNTPAbsenteAncienne = "NTP : service absent"

// SessionLocale décrit une session de console ouverte sur le boîtier,
// déposée par POST /agent/v1/sessions (partie "meta" ; l'enregistrement
// asciicast v2 est la partie "cast").
type SessionLocale struct {
	Port          string `json:"port"`
	UtilisateurID int64  `json:"utilisateur_id"`
	Identifiant   string `json:"identifiant"`
	Debut         int64  `json:"debut"`
	Fin           int64  `json:"fin"`
	Octets        int64  `json:"octets"`
}

// Outils lancés depuis le hub (OutilLancer.Type, ResultatOutil.Type).
const (
	OutilCapture    = "capture"
	OutilScan       = "scan"
	OutilPing       = "ping"
	OutilTraceroute = "traceroute"
	OutilDNS        = "dns"
)

// Dépôt d'une capture par le boîtier (POST /agent/v1/captures).
const (
	// TailleMaxCapture borne le corps d'un dépôt : 200 Mio.
	TailleMaxCapture = 200 << 20
	// EnteteSHA256 porte l'empreinte SHA-256 du corps, en hexadécimal.
	EnteteSHA256 = "X-Relais-SHA256"
)

// OutilLancer demande au boîtier de lancer un outil, avec les mêmes
// validations et limites que depuis le boîtier. Params dépend du type :
// capture (interface, filtre, duree en secondes, taille_max en octets),
// scan (profil, cible), ping (cible, nombre), traceroute (cible),
// dns (nom, serveur).
type OutilLancer struct {
	ID            string            `json:"id"` // choisi par le hub
	Type          string            `json:"type"`
	Params        map[string]string `json:"params"`
	UtilisateurID int64             `json:"utilisateur_id"`
}

// OutilArreter demande l'arrêt d'un outil en cours.
type OutilArreter struct {
	ID string `json:"id"`
}

// OutilLigne est une ligne de sortie d'un outil, au fil de l'eau.
type OutilLigne struct {
	ID    string `json:"id"`
	Ligne string `json:"ligne"`
}

// OutilFin signale la fin d'un outil. Erreur seule : demande refusée
// avant tout lancement. Capture : le fichier a été déposé par
// POST /agent/v1/captures?outil=<id> avant ce message.
type OutilFin struct {
	ID       string         `json:"id"`
	Resultat *ResultatOutil `json:"resultat,omitempty"`
	Capture  bool           `json:"capture,omitempty"`
	Erreur   string         `json:"erreur,omitempty"`
}

// ResultatOutil est le résultat d'un outil fini.
type ResultatOutil struct {
	Type   string     `json:"type"`
	Debut  int64      `json:"debut"`
	Fin    int64      `json:"fin"`
	Lignes []string   `json:"lignes,omitempty"` // les dernières seulement (voir docs/protocole-agent.md)
	Hotes  []HoteScan `json:"hotes,omitempty"`  // scan
	Erreur string     `json:"erreur,omitempty"` // outil lancé puis en échec
}

// HoteScan est un hôte trouvé par un scan.
type HoteScan struct {
	IP        string `json:"ip"`
	MAC       string `json:"mac,omitempty"`
	Fabricant string `json:"fabricant,omitempty"`
	Nom       string `json:"nom,omitempty"`
	Ports     []int  `json:"ports,omitempty"`
	Banniere  string `json:"banniere,omitempty"`
	// Description (agent 1.2.0) : nom annoncé en mDNS, souvent le modèle.
	Description string `json:"description,omitempty"`
	// Genre (agent 1.3.0) : "camera" ou "reseau" quand le boîtier l'a
	// reconnu à ses réponses.
	Genre string `json:"genre,omitempty"`
}

// Équipements et opérations préparées (jalon 6). Référence :
// docs/protocole-agent.md, § 17 ; lignes structurées : docs/en/scripts.md.
const (
	// boîtier → hub
	TExecutionDonnees  = "execution.donnees"
	TFichierDepose     = "fichier.depose"
	TOperationDemarrer = "operation.demarrer"

	// hub → boîtier
	TOperation        = "operation"
	TOperationAnnuler = "operation.annuler"
)

// OrigineClient : exécution d'une opération préparée, lancée par le
// client sur la page web locale du boîtier (ExecutionLancer.Origine).
const OrigineClient = "client"

// DonneesOctetsMax borne les lignes d'un message execution.donnees
// (somme des clés et valeurs) : l'agent découpe au-delà, sous la taille
// maximale d'un message reçu par le hub.
const DonneesOctetsMax = 192 << 10

// ExecutionDonnees porte les lignes structurées (« @equipement … ») d'une
// exécution, retirées de sa sortie lisible et masquées comme elle.
// Envoyées à la fin de l'exécution, avant execution.fin (et avant
// execution.locale), en une ou plusieurs parties numérotées à partir de
// 1 ; Derniere marque la dernière, qui porte Ignorees : lignes mal formées
// ou au-delà de lignes.ParExecutionMax. Une exécution sans ligne
// structurée n'envoie rien.
type ExecutionDonnees struct {
	ID       string         `json:"id"`
	Partie   int            `json:"partie"`
	Derniere bool           `json:"derniere"`
	Ignorees int            `json:"ignorees,omitempty"`
	Lignes   []lignes.Ligne `json:"lignes"`
}

// FichierDepose annonce un fichier écrit par un équipement dans le dossier
// des dépôts TFTP du boîtier (Origine : adresse de l'équipement) ; le
// boîtier le téléverse ensuite par POST /agent/v1/depots?origine=tftp
// (EnteteNom, EnteteSHA256), puis le renomme en .envoye.
type FichierDepose struct {
	Nom     string `json:"nom"`
	Taille  int64  `json:"taille"`
	SHA256  string `json:"sha256"`
	Origine string `json:"origine"`
	Quand   int64  `json:"quand"`
	// Execution : celle dont la fenêtre a admis le dépôt (agent 1.0.0 et
	// suivants) ; vide : dépôt d'un agent plus ancien, que rien n'attendait.
	Execution string `json:"execution,omitempty"`
}

// Dépôts typés (POST /agent/v1/depots) : relais_deposer --type pose
// EnteteTypeDepot ; un dépôt TFTP remonté porte ParamOrigineDepot=
// OrigineDepotTFTP et, depuis l'agent 1.0.0, ParamExecutionDepot :
// l'exécution qui l'attendait.
const (
	EnteteTypeDepot     = "X-Relais-Type"
	ParamOrigineDepot   = "origine"
	OrigineDepotTFTP    = "tftp"
	ParamExecutionDepot = "execution"

	TypeDepotRunning = "running"
	TypeDepotStartup = "startup"
	TypeDepotAutre   = "autre"
)

// TypeDepotValide dit si t est un type de dépôt (configuration).
func TypeDepotValide(t string) bool {
	return t == TypeDepotRunning || t == TypeDepotStartup || t == TypeDepotAutre
}

// Operation est une opération préparée sur le hub et gardée sur le
// boîtier jusqu'à Jusqua (Unix) : le client la lance d'un bouton.
// Jamais de secret : les identifiants partent du hub au lancement
// (OperationDemarrer, puis execution.lancer d'origine OrigineClient).
// Fichiers : préparés comme par fichier.preparer, servis jusqu'à Jusqua.
// Etapes : celles du manifeste, montrées en voyants.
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

// OperationAnnuler retire une opération du boîtier.
type OperationAnnuler struct {
	ID int64 `json:"id"`
}

// OperationDemarrer : le client a appuyé sur « Démarrer » (boîtier →
// hub). Le hub vérifie l'opération (pour ce boîtier, ni expirée ni
// annulée) et répond par execution.lancer, secrets compris.
type OperationDemarrer struct {
	ID int64 `json:"id"`
}
