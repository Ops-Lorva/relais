// Package agentproto décrit le protocole entre le hub et les boîtiers :
// messages de contrôle JSON en trames texte, flux de terminal en trames
// binaires multiplexées par canal. Référence : docs/protocole-agent.md.
package agentproto

import (
	"encoding/json"
	"errors"
	"io"
	"strings"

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
)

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

// Flux est un flux de terminal ouvert sur un boîtier (console ou shell).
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
	Etat         Etat   `json:"etat"`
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
}

// Reseau est le réseau du boîtier côté client.
type Reseau struct {
	Profil     string   `json:"profil"`
	Adresses   []string `json:"adresses"`
	Passerelle string   `json:"passerelle"`
	Voisin     *Voisin  `json:"voisin"`
}

// Voisin est l'équipement vu en CDP ou LLDP sur le port réseau du boîtier.
type Voisin struct {
	Nom       string `json:"nom"`
	Port      string `json:"port"`
	Protocole string `json:"protocole"`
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
	Type   string `json:"type"` // "console" (seul servi au J1) | "shell"
	Port   string `json:"port"`
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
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
}

// Technicien est un utilisateur autorisé sur le boîtier, avec l'empreinte
// de son PIN (base64 standard), jamais le PIN lui-même.
type Technicien struct {
	UtilisateurID int64          `json:"utilisateur_id"`
	Identifiant   string         `json:"identifiant"`
	Nom           string         `json:"nom"`
	KDF           pin.Parametres `json:"kdf"`
	Empreinte     string         `json:"empreinte"`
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
