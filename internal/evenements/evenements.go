// Package evenements carries the catalog of the hub's events and an
// in-memory bus: the packages that act publish, the notifications
// subscribe. Publishing never blocks the emitter.
package evenements

import (
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// Type identifies an event.
type Type string

// Event types.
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
	// HubSauvegardeRetention: fewer backups kept: retention lowered
	// (Detail["motif"] "baisse", ["avant"], ["garder"]) or archives
	// removed by it (["motif"] "rotation", ["garder"], ["retirees"]).
	HubSauvegardeRetention Type = "hub.sauvegarde_retention"
	// Milestone 5. ExecutionEchec: Detail["execution"] (id), ["script"].
	ExecutionEchec Type = "execution.echec"
	// MajAgentEchec: Detail["version"], ["raison"].
	MajAgentEchec Type = "maj_agent.echec"
	// CleNonReconnue: the box refuses the hub's publishing key
	// (Detail["cle"]); a technician must accept it on site.
	CleNonReconnue Type = "cle.non_reconnue"
	// IsolementReseau: the box's kernel does not close the tunnel to the
	// scripts (Detail["raison"]).
	IsolementReseau Type = "scripts.isolement_reseau"
	// Milestone 6. OperationTerminee, OperationEchec: prepared operation
	// launched by the customer, Detail["operation"] (id), ["script"],
	// ["execution"], ["erreur"] for a failure.
	OperationTerminee Type = "operation.terminee"
	OperationEchec    Type = "operation.echec"
	// EquipementNonRevenu: console without an answer after a reboot (@alerte
	// of a script); Detail["connexion"] (console:consoleN, ssh:<adresse>),
	// ["nom"] (displayed name), ["message"], ["execution"]. The value stays:
	// it is stored in the subscriptions and the webhooks. EquipementNouveau:
	// no longer published since 0.7 (no inventory), outside the catalog; the
	// constant stays for the old stored values.
	EquipementNonRevenu Type = "equipement.non_revenu"
	EquipementNouveau   Type = "equipement.nouveau"
	// MCP step 3. CLIRequestPending: an API key's command request waits for
	// a human's approval; Detail["request"] (id), ["equipment"] (name).
	CLIRequestPending Type = "cli.request_pending"
	// UtilisateurDroits: an account's role, rights group or sites changed
	// (SujetID; Detail["nom"], ["groupe"] when the account page saved it).
	// Also read by internal/acces, which closes what the account no longer
	// sees.
	UtilisateurDroits Type = "utilisateur.droits"
)

// Internal events: published on the bus for the hub's subscribers
// (closing of terminals and jumps, internal/acces), absent from the
// catalog, hence never notified.
const (
	// UtilisateurCleRetiree: SSH key removed (SujetID, Detail["empreinte"]).
	UtilisateurCleRetiree Type = "utilisateur.cle_retiree"
)

// Audience says who can receive an event; the values combine.
type Audience int

const (
	// AudienceSite: the admins and the technicians of the box's site.
	AudienceSite Audience = 1 << iota
	// AudienceAdmin: the admins.
	AudienceAdmin
	// AudienceCompte: only the user who is the event's subject.
	AudienceCompte
)

// Definition describes an event type of the catalog.
type Definition struct {
	Type        Type
	Audience    Audience
	ParDefaut   bool // subscription checked as long as the user has chosen nothing
	Obligatoire bool // cannot be unchecked
}

// Catalogue lists all the events, in display order.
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
	{UtilisateurDroits, AudienceAdmin, true, false},
	{ConnexionEchecs, AudienceAdmin | AudienceCompte, true, false},
	{CompteSecurite, AudienceCompte, true, true},
	{ReglagesModifies, AudienceAdmin, false, false},
	{TunnelRenumerote, AudienceAdmin, true, false},
	{HubSauvegardeEchec, AudienceAdmin, true, false},
	{HubSauvegardeRetention, AudienceAdmin, true, false},
	{ExecutionEchec, AudienceSite, true, false},
	{MajAgentEchec, AudienceAdmin, true, false},
	{CleNonReconnue, AudienceAdmin, true, false},
	{IsolementReseau, AudienceAdmin, true, false},
	{OperationTerminee, AudienceSite, true, false},
	{OperationEchec, AudienceSite, true, false},
	{EquipementNonRevenu, AudienceSite, true, false},
	{CLIRequestPending, AudienceSite, true, false},
}

// Definir returns t's definition; false if t is not in the catalog.
func Definir(t Type) (Definition, bool) {
	for _, d := range Catalogue {
		if d.Type == t {
			return d, true
		}
	}
	return Definition{}, false
}

// Evenement is a fact published on the bus.
type Evenement struct {
	Type      Type
	Quand     time.Time
	BoitierID *int64 // box concerned
	SujetID   *int64 // user concerned
	ActeurID  *int64 // user who acted
	Acteur    string // displayed name of the actor ("console", "système"…)
	Detail    map[string]string
}

// tailleFile is the depth of each subscriber's queue.
const tailleFile = 1024

// Bus distributes the events to its subscribers. A nil bus does nothing.
type Bus struct {
	mu      sync.RWMutex
	abonnes []chan Evenement
	pertes  atomic.Uint64
}

// NouveauBus returns a bus without subscribers.
func NouveauBus() *Bus {
	return &Bus{}
}

// Publier hands e to each subscriber without waiting; a subscriber whose
// queue is full loses the event, counted in Pertes.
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

// Abonner calls f for each event published afterwards, in a goroutine of
// this subscriber's own, one event at a time. A panic of f is logged and
// does not stop the subscription.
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

// appeler isolates the subscriber: its panic is logged, not propagated to
// the hub.
func appeler(f func(Evenement), e Evenement) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("evenements: abonné en panique sur %s : %v", e.Type, r)
		}
	}()
	f(e)
}

// Pertes returns the number of events lost for lack of room.
func (b *Bus) Pertes() uint64 {
	if b == nil {
		return 0
	}
	return b.pertes.Load()
}
