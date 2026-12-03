// Package app porte les dépendances partagées du hub et les contrats entre
// paquets : configuration, accès aux boîtiers, utilisateur courant.
package app

import (
	"context"
	"database/sql"
	"net/netip"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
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
	SourceCle   string // "env" | "fichier"
	Cle         []byte // clé maîtresse, 32 octets
}

// Deps regroupe ce dont les paquets de fonctionnalité ont besoin.
type Deps struct {
	DB     *sql.DB
	Cles   *chiffrement.Trousseau
	Agents Agents
	Cfg    Config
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
}

// Utilisateur est l'utilisateur connecté, placé dans le contexte de la requête.
type Utilisateur struct {
	ID        int64
	Nom       string
	Email     string
	Role      string // "admin" | "technicien"
	TousSites bool
	Sites     []int64 // sites autorisés quand TousSites est faux
}

// EstAdmin dit si l'utilisateur a le rôle admin.
func (u *Utilisateur) EstAdmin() bool {
	return u != nil && u.Role == "admin"
}
