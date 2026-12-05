// Package evenements porte le catalogue des événements du hub et un bus en
// mémoire : les paquets qui agissent publient, les notifications s'abonnent.
// Publier ne bloque jamais l'émetteur.
package evenements

import (
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// Type identifie un événement.
type Type string

// Types d'événements.
const (
	BoitierEnLigne       Type = "boitier.en_ligne"
	BoitierHorsLigne     Type = "boitier.hors_ligne"
	BoitierAppaire       Type = "boitier.appaire"
	BoitierRevoque       Type = "boitier.revoque"
	BoitierDeplace       Type = "boitier.deplace"
	BoitierTechnicien    Type = "boitier.technicien"
	BoitierPINRefuse     Type = "boitier.pin_refuse"
	BoitierProfilRetour  Type = "boitier.profil_retour"
	BoitierSSH           Type = "boitier.ssh"
	TerminalOuvert       Type = "terminal.ouvert"
	UtilisateurCree      Type = "utilisateur.cree"
	UtilisateurDesactive Type = "utilisateur.desactive"
	ConnexionEchecs      Type = "connexion.echecs"
	CompteSecurite       Type = "compte.securite"
	ReglagesModifies     Type = "reglages.modifies"
	TunnelRenumerote     Type = "tunnel.renumerote"
	HubSauvegardeEchec   Type = "hub.sauvegarde_echec"
	// Jalon 5. ExecutionEchec : Detail["execution"] (id), ["script"].
	ExecutionEchec Type = "execution.echec"
	// MajAgentEchec : Detail["version"], ["raison"].
	MajAgentEchec Type = "maj_agent.echec"
	// CleNonReconnue : le boîtier refuse la clé de publication du hub
	// (Detail["cle"]) ; un technicien doit l'accepter sur place.
	CleNonReconnue Type = "cle.non_reconnue"
	// IsolementReseau : le noyau du boîtier ne ferme pas le tunnel aux
	// scripts (Detail["raison"]).
	IsolementReseau Type = "scripts.isolement_reseau"
	// Jalon 6. OperationTerminee, OperationEchec : opération préparée
	// lancée par le client, Detail["operation"] (id), ["script"],
	// ["execution"], ["erreur"] pour un échec.
	OperationTerminee Type = "operation.terminee"
	OperationEchec    Type = "operation.echec"
	// EquipementNonRevenu : console sans réponse après un redémarrage
	// (@alerte d'un script) ; Detail["connexion"] (console:consoleN,
	// ssh:<adresse>), ["nom"] (nom affiché), ["message"], ["execution"].
	// La valeur reste : elle est stockée dans les abonnements et les
	// webhooks. EquipementNouveau : plus publié depuis la 0.7 (aucun
	// inventaire), hors catalogue ; la constante reste pour les anciennes
	// valeurs stockées.
	EquipementNonRevenu Type = "equipement.non_revenu"
	EquipementNouveau   Type = "equipement.nouveau"
)

// Événements internes : publiés sur le bus pour les abonnés du hub
// (fermeture des terminaux et rebonds, internal/acces), absents du
// catalogue, donc jamais notifiés.
const (
	// UtilisateurDroits : sites retirés ou rôle changé (SujetID).
	UtilisateurDroits Type = "utilisateur.droits"
	// UtilisateurCleRetiree : clé SSH retirée (SujetID, Detail["empreinte"]).
	UtilisateurCleRetiree Type = "utilisateur.cle_retiree"
)

// Audience dit qui peut recevoir un événement ; les valeurs se combinent.
type Audience int

const (
	// AudienceSite : les admins et les techniciens du site du boîtier.
	AudienceSite Audience = 1 << iota
	// AudienceAdmin : les admins.
	AudienceAdmin
	// AudienceCompte : le seul utilisateur sujet de l'événement.
	AudienceCompte
)

// Definition décrit un type d'événement du catalogue.
type Definition struct {
	Type        Type
	Audience    Audience
	ParDefaut   bool // abonnement coché tant que l'utilisateur n'a rien choisi
	Obligatoire bool // impossible à décocher
}

// Catalogue liste tous les événements, dans l'ordre d'affichage.
var Catalogue = []Definition{
	{BoitierEnLigne, AudienceSite, false, false},
	{BoitierHorsLigne, AudienceSite, true, false},
	{BoitierAppaire, AudienceAdmin, true, false},
	{BoitierRevoque, AudienceAdmin, true, false},
	{BoitierDeplace, AudienceSite, false, false},
	{BoitierTechnicien, AudienceSite, true, false},
	{BoitierPINRefuse, AudienceSite, true, false},
	{BoitierProfilRetour, AudienceSite, true, false},
	{BoitierSSH, AudienceSite, false, false},
	{TerminalOuvert, AudienceSite, false, false},
	{UtilisateurCree, AudienceAdmin, true, false},
	{UtilisateurDesactive, AudienceAdmin, true, false},
	{ConnexionEchecs, AudienceAdmin | AudienceCompte, true, false},
	{CompteSecurite, AudienceCompte, true, true},
	{ReglagesModifies, AudienceAdmin, false, false},
	{TunnelRenumerote, AudienceAdmin, true, false},
	{HubSauvegardeEchec, AudienceAdmin, true, false},
	{ExecutionEchec, AudienceSite, true, false},
	{MajAgentEchec, AudienceAdmin, true, false},
	{CleNonReconnue, AudienceAdmin, true, false},
	{IsolementReseau, AudienceAdmin, true, false},
	{OperationTerminee, AudienceSite, true, false},
	{OperationEchec, AudienceSite, true, false},
	{EquipementNonRevenu, AudienceSite, true, false},
}

// Definir rend la définition de t ; faux si t n'est pas au catalogue.
func Definir(t Type) (Definition, bool) {
	for _, d := range Catalogue {
		if d.Type == t {
			return d, true
		}
	}
	return Definition{}, false
}

// Evenement est un fait publié sur le bus.
type Evenement struct {
	Type      Type
	Quand     time.Time
	BoitierID *int64 // boîtier concerné
	SujetID   *int64 // utilisateur concerné
	ActeurID  *int64 // utilisateur qui a agi
	Acteur    string // nom affiché de l'acteur ("console", "système"…)
	Detail    map[string]string
}

// tailleFile est la profondeur de la file de chaque abonné.
const tailleFile = 1024

// Bus distribue les événements à ses abonnés. Un bus nil ne fait rien.
type Bus struct {
	mu      sync.RWMutex
	abonnes []chan Evenement
	pertes  atomic.Uint64
}

// NouveauBus rend un bus sans abonné.
func NouveauBus() *Bus {
	return &Bus{}
}

// Publier remet e à chaque abonné sans attendre ; un abonné dont la file
// est pleine perd l'événement, compté dans Pertes.
func (b *Bus) Publier(e Evenement) {
	if b == nil {
		return
	}
	if e.Quand.IsZero() {
		e.Quand = time.Now()
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, c := range b.abonnes {
		select {
		case c <- e:
		default:
			if n := b.pertes.Add(1); n == 1 || n%tailleFile == 0 {
				log.Printf("evenements: file d'un abonné pleine, %d événement(s) perdu(s) (dernier : %s)", n, e.Type)
			}
		}
	}
}

// Abonner appelle f pour chaque événement publié ensuite, dans une
// goroutine propre à cet abonné, un événement à la fois. Une panique de f
// est loguée et n'arrête pas l'abonnement.
func (b *Bus) Abonner(f func(Evenement)) {
	if b == nil {
		return
	}
	c := make(chan Evenement, tailleFile)
	b.mu.Lock()
	b.abonnes = append(b.abonnes, c)
	b.mu.Unlock()
	go func() {
		for e := range c {
			appeler(f, e)
		}
	}()
}

// appeler isole l'abonné : sa panique est loguée, pas propagée au hub.
func appeler(f func(Evenement), e Evenement) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("evenements: abonné en panique sur %s : %v", e.Type, r)
		}
	}()
	f(e)
}

// Pertes rend le nombre d'événements perdus faute de place.
func (b *Bus) Pertes() uint64 {
	if b == nil {
		return 0
	}
	return b.pertes.Load()
}
