// Package app porte les dépendances partagées du hub et les contrats entre
// paquets : configuration, accès aux boîtiers, utilisateur courant.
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

// Version est remplacée à la compilation par -ldflags "-X …/internal/app.Version=…".
var Version = "dev"

// Config est la configuration du hub, lue dans l'environnement par ChargerConfig.
type Config struct {
	Ecoute         string // RELAIS_LISTEN
	EcouteAgents   string // RELAIS_AGENT_LISTEN
	Donnees        string // RELAIS_DATA_DIR
	URLAgent       string // RELAIS_AGENT_URL, URL de secours remise aux boîtiers
	CookieSecure   bool   // RELAIS_COOKIE_SECURE
	TailleMaxEnvoi int64  // RELAIS_MAX_UPLOAD
	URLOUI         string // RELAIS_OUI_URL : registre des préfixes MAC, « off » pour ne rien télécharger
	// ProxiesFiables : RELAIS_TRUSTED_PROXIES, proxies dont on croit le
	// X-Forwarded-For (voir AdresseClient).
	ProxiesFiables []netip.Prefix
	// URLPublique : RELAIS_PUBLIC_URL, schéma et hôte publics du hub, sans
	// chemin. Défaut : ceux de RELAIS_AGENT_URL s'il est en https.
	URLPublique string
	// RPID : RELAIS_WEBAUTHN_RP_ID, défaut l'hôte de URLPublique ; vide,
	// les passkeys sont désactivées.
	RPID string
	// WGEndpoint : RELAIS_WG_ENDPOINT, hôte:port du tunnel vu des boîtiers ;
	// vide, le tunnel est désactivé.
	WGEndpoint string
	WGPort     int // RELAIS_WG_PORT, port UDP d'écoute dans le conteneur
	// ReseauxHote : RELAIS_HOST_NETWORKS, réseaux de l'hôte à ne pas
	// chevaucher avec celui du tunnel.
	ReseauxHote []netip.Prefix
	// SSHListen : RELAIS_SSH_LISTEN, adresse d'écoute du rebond SSH,
	// ":2222" par défaut ; vide (RELAIS_SSH_LISTEN=off), rebond désactivé.
	SSHListen string
	// SSHHote, SSHPort : RELAIS_SSH_HOST, nom (ou adresse) et port publics
	// du rebond donnés dans /profile, quand l'hôte de URLPublique passe
	// par un proxy HTTP ou que Docker publie un autre port. Vides : hôte
	// de URLPublique, port de SSHListen.
	SSHHote, SSHPort string
	// Sauvegardes : RELAIS_BACKUP_DIR, dossier des archives de sauvegarde,
	// volume séparé de Donnees.
	Sauvegardes string
	SourceCle   string // "env" | "fichier"
	// FichierCle : RELAIS_MASTER_KEY_FILE, vide si la clé vient de
	// l'environnement ; jamais repris dans une sauvegarde.
	FichierCle string
	Cle        []byte // clé maîtresse, 32 octets
	// DepotAgent : RELAIS_AGENT_APT_URL, dépôt APT dont l'index signé
	// authentifie les paquets de l'agent récupérés ; vide, le dépôt
	// officiel (depotapt.URLOfficielle).
	DepotAgent string
	// ClesDepotAgent : contenu de RELAIS_AGENT_APT_KEY_FILE, clé publique
	// armurée de ce dépôt ; vide, la clé officielle figée dans le binaire.
	ClesDepotAgent []byte
}

// Deps regroupe ce dont les paquets de fonctionnalité ont besoin.
type Deps struct {
	DB     *sql.DB
	Cles   *chiffrement.Trousseau
	Agents Agents
	Cfg    Config
	// Evenements reçoit les faits publiés par les paquets ; nil accepté.
	Evenements *evenements.Bus
	// Tunnel est le serveur WireGuard du hub.
	Tunnel Tunnel
	// Rebond est l'écoute du rebond SSH ; nil s'il ne tourne pas.
	Rebond Rebond
}

// Rebond est l'écoute du rebond SSH du hub, vue des pages de réglages.
type Rebond interface {
	// Ecoute rend l'adresse de l'écoute en cours, vide s'il n'y en a pas.
	Ecoute() string
	// Rouvrir ouvre l'écoute sur adresse puis ferme l'ancienne ; en cas
	// d'échec, l'ancienne reste ouverte. Les connexions établies restent.
	Rouvrir(adresse string) error
}

// Agents est l'accès aux boîtiers connectés, fourni par la passerelle.
type Agents interface {
	// EnLigne dit si le boîtier a une connexion d'agent ouverte.
	EnLigne(boitierID int64) bool
	// OuvrirFlux ouvre un flux sur le boîtier ; o.Canal est ignoré,
	// la passerelle attribue le canal.
	OuvrirFlux(ctx context.Context, boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error)
	// Envoyer envoie un message texte à un boîtier connecté.
	Envoyer(boitierID int64, m agentproto.Message) error
	// Diffuser envoie un message à tous les boîtiers connectés et rend
	// le nombre de boîtiers atteints.
	Diffuser(m agentproto.Message) int
	// SurConnexion enregistre un crochet appelé à chaque boîtier qui se
	// connecte (après son bonjour).
	SurConnexion(f func(boitierID int64))
	// SurMessage enregistre un crochet appelé pour chaque message de type t
	// que la passerelle ne traite pas elle-même, hors de la boucle de lecture
	// mais dans l'ordre de réception, un message après l'autre par boîtier.
	SurMessage(t string, f func(boitierID int64, m agentproto.Message))
	// SurEtat enregistre un crochet appelé pour chaque état remonté par un
	// boîtier (bonjour puis etat), après son enregistrement, dans l'ordre
	// de réception ; le crochet ne doit pas bloquer.
	SurEtat(f func(boitierID int64, e agentproto.Etat))
	// Fermer ferme la connexion du boîtier (révocation) ; sans effet s'il
	// est hors ligne.
	Fermer(boitierID int64, raison string)
	// Adresse rend l'IP source de la connexion courante du boîtier, la
	// valeur zéro s'il est hors ligne.
	Adresse(boitierID int64) netip.Addr
	// ViaTunnel dit si la connexion courante du boîtier passe par le
	// tunnel WireGuard ; faux en secours (URL publique) ou hors ligne.
	ViaTunnel(boitierID int64) bool
}

// Tunnel est le serveur WireGuard du hub, vu des paquets de fonctionnalité.
type Tunnel interface {
	// Actif dit si le tunnel est configuré et démarré.
	Actif() bool
	// AttribuerIP réserve une adresse libre du réseau du tunnel, dans tx.
	AttribuerIP(ctx context.Context, tx *sql.Tx) (netip.Addr, error)
	// AjouterPair déclare la clé publique WireGuard du boîtier et son IP.
	AjouterPair(ctx context.Context, boitierID int64, cle string, ip netip.Addr) error
	// RetirerPair retire le pair du boîtier.
	RetirerPair(ctx context.Context, boitierID int64) error
	// ConfigBoitier rend la configuration de tunnel à remettre au boîtier.
	ConfigBoitier(ctx context.Context, boitierID int64) (agentproto.Tunnel, error)
}

// Utilisateur est l'utilisateur connecté, placé dans le contexte de la requête.
type Utilisateur struct {
	ID        int64
	Nom       string
	Email     string
	Role      string // "admin" (groupe Administrateur) | "technicien" (tout autre groupe)
	TousSites bool
	Sites     []int64 // sites autorisés quand TousSites est faux
	Droits    Droits  // droits du groupe du compte (internal/droits)
}

// EstAdmin dit si l'utilisateur est du groupe Administrateur : tous les
// droits, tous les sites.
func (u *Utilisateur) EstAdmin() bool {
	return u != nil && u.Role == "admin"
}

// Peut dit si l'utilisateur a le droit (code d'internal/droits).
func (u *Utilisateur) Peut(droit string) bool {
	switch {
	case u == nil:
		return false
	case u.Role == "admin":
		return true
	case !u.Droits[droit]:
		return false
	}
	// Gestion et administration portent sur tout le hub : un compte limité
	// à certains sites n'en garde que les droits de terrain.
	return u.TousSites || droits.Terrain(droit)
}

// PeutUn dit si l'utilisateur a au moins un des droits.
func (u *Utilisateur) PeutUn(droits ...string) bool {
	for _, d := range droits {
		if u.Peut(d) {
			return true
		}
	}
	return false
}

// Droits est l'ensemble des droits d'un compte. Il se lit de la colonne
// droits de la vue utilisateur_droits (« a,b,c »).
type Droits map[string]bool

// Scan lit la liste « a,b,c ».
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
