// Package passerelle accepte les boîtiers : appairage par l'API publique,
// connexion WebSocket authentifiée, flux vers les boîtiers.
package passerelle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/configs"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/majagent"
	"github.com/Ops-Lorva/relais/internal/outils"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/sessions"
	"github.com/Ops-Lorva/relais/internal/transferts"
)

const (
	// tailleMaxMessage borne chaque message reçu d'un boîtier, texte ou binaire.
	tailleMaxMessage = 512 << 10
	// fileFluxMax est le nombre de trames en attente de lecture sur un flux ;
	// au-delà, le flux est fermé (raison « débordement »).
	fileFluxMax = 256
	// fileMessagesMax est le nombre de messages d'un boîtier en attente de
	// leurs crochets SurMessage ; au-delà, la connexion est coupée.
	fileMessagesMax = 256
	// tailleMaxTrame découpe les écritures vers le boîtier.
	tailleMaxTrame = 32 << 10
	// intervalleVu espace les mises à jour de boitiers.vu_le.
	intervalleVu = 10 * time.Second
)

// ErrHorsLigne est rendue pour un boîtier sans connexion d'agent.
var ErrHorsLigne = errors.New("passerelle: boîtier hors ligne")

// Passerelle tient les connexions des boîtiers et implémente app.Agents.
type Passerelle struct {
	d *app.Deps

	// maintenant est l'horloge, remplaçable dans les tests.
	maintenant func() time.Time
	limiteur   *limiteur

	// Délais du protocole, réduits dans les tests.
	delaiBonjour    time.Duration // bonjour attendu après l'ouverture
	delaiInactivite time.Duration // silence toléré du boîtier
	delaiEcriture   time.Duration // écriture d'un message vers le boîtier
	intervallePing  time.Duration

	mu         sync.Mutex
	connexions map[int64]*connexion
	crochets   []func(boitierID int64)
	messages   map[string][]func(boitierID int64, m agentproto.Message)
	etats      []func(boitierID int64, e agentproto.Etat)
}

var _ app.Agents = (*Passerelle)(nil)

// New rend la passerelle du hub.
func New(d *app.Deps) *Passerelle {
	return &Passerelle{
		d:               d,
		maintenant:      time.Now,
		limiteur:        nouveauLimiteur(appairagesParFenetre, fenetreAppairage),
		delaiBonjour:    10 * time.Second,
		delaiInactivite: 90 * time.Second, // trois etat manqués
		delaiEcriture:   10 * time.Second,
		intervallePing:  20 * time.Second,
		connexions:      map[int64]*connexion{},
		messages:        map[string][]func(int64, agentproto.Message){},
	}
}

// Register monte POST /api/v1/pairing sur le routeur web.
func (p *Passerelle) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/pairing", p.appairage)
}

// HandlerAgents sert tout /agent/v1 : la connexion WebSocket des boîtiers,
// le téléchargement des fichiers préparés, des scripts signés et des
// paquets de l'agent, le dépôt des sessions locales, des captures et des
// fichiers produits par les scripts. Chaque route authentifie le boîtier
// par son jeton.
func (p *Passerelle) HandlerAgents() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/agent/v1", p.servirAgent)
	mux.Handle("GET /agent/v1/files/{id}", transferts.Handler(p.d))
	mux.Handle("POST /agent/v1/sessions", sessions.HandlerDepot(p.d))
	mux.Handle("POST /agent/v1/captures", outils.HandlerCaptures(p.d))
	mux.Handle("GET /agent/v1/scripts/{slug}/{version}", publication.HandlerTelechargement(p.d))
	mux.Handle("GET /agent/v1/updates/{id}", majagent.HandlerTelechargement(p.d))
	mux.Handle("POST /agent/v1/depots", depots(p.d))
	return mux
}

// depots sert POST /agent/v1/depots : un dépôt TFTP remonté
// (?origine=tftp, sans exécution) va aux configurations, les autres aux
// dépôts des exécutions.
func depots(d *app.Deps) http.Handler {
	execution, tftp := executions.HandlerDepots(d), configs.HandlerTFTP(d)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(agentproto.ParamOrigineDepot) == agentproto.OrigineDepotTFTP {
			tftp.ServeHTTP(w, r)
			return
		}
		execution.ServeHTTP(w, r)
	})
}

func (p *Passerelle) connexion(boitierID int64) *connexion {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connexions[boitierID]
}

func (p *Passerelle) EnLigne(boitierID int64) bool {
	return p.connexion(boitierID) != nil
}

func (p *Passerelle) Envoyer(boitierID int64, m agentproto.Message) error {
	c := p.connexion(boitierID)
	if c == nil {
		return ErrHorsLigne
	}
	return c.envoyer(m)
}

// Diffuser envoie le message à tous les boîtiers connectés, en parallèle :
// un boîtier lent ne retarde pas les autres.
func (p *Passerelle) Diffuser(m agentproto.Message) int {
	b, err := json.Marshal(m)
	if err != nil {
		return 0
	}
	p.mu.Lock()
	cibles := make([]*connexion, 0, len(p.connexions))
	for _, c := range p.connexions {
		cibles = append(cibles, c)
	}
	p.mu.Unlock()

	var wg sync.WaitGroup
	var mu sync.Mutex
	n := 0
	for _, c := range cibles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c.ecrireTexte(b) == nil {
				mu.Lock()
				n++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return n
}

func (p *Passerelle) SurConnexion(f func(boitierID int64)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.crochets = append(p.crochets, f)
}

func (p *Passerelle) SurMessage(t string, f func(boitierID int64, m agentproto.Message)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.messages[t] = append(p.messages[t], f)
}

// SurEtat enregistre un crochet appelé pour chaque état reçu (bonjour puis
// etat), après son enregistrement, dans la boucle de lecture : les états
// d'un boîtier arrivent dans l'ordre ; le crochet ne doit pas bloquer.
func (p *Passerelle) SurEtat(f func(boitierID int64, e agentproto.Etat)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.etats = append(p.etats, f)
}

// signalerEtat appelle les crochets SurEtat.
func (p *Passerelle) signalerEtat(boitierID int64, e agentproto.Etat) {
	p.mu.Lock()
	crochets := append([]func(int64, agentproto.Etat){}, p.etats...)
	p.mu.Unlock()
	for _, f := range crochets {
		f(boitierID, e)
	}
}

func (p *Passerelle) crochetsMessage(t string) []func(int64, agentproto.Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]func(int64, agentproto.Message){}, p.messages[t]...)
}

// Fermer retire tout de suite la connexion du boîtier, puis la ferme avec
// la raison donnée. Le boîtier est hors ligne dès le retour.
func (p *Passerelle) Fermer(boitierID int64, raison string) {
	p.mu.Lock()
	c := p.connexions[boitierID]
	if c != nil {
		delete(p.connexions, boitierID)
		c.retiree = true
	}
	p.mu.Unlock()
	if c != nil {
		go c.ws.Close(websocket.StatusNormalClosure, raison)
	}
}

func (p *Passerelle) Adresse(boitierID int64) netip.Addr {
	if c := p.connexion(boitierID); c != nil {
		return c.adresse
	}
	return netip.Addr{}
}

func (p *Passerelle) ViaTunnel(boitierID int64) bool {
	c := p.connexion(boitierID)
	return c != nil && c.viaTunnel
}

// publier publie un événement du boîtier sur le bus.
func (p *Passerelle) publier(t evenements.Type, boitierID int64, nom string) {
	p.d.Evenements.Publier(evenements.Evenement{
		Type: t, Quand: p.maintenant(), BoitierID: &boitierID, Detail: map[string]string{"nom": nom},
	})
}

// OuvrirFlux ouvre un flux sur le boîtier et attend sa réponse. Le canal
// demandé est ignoré : la passerelle l'attribue.
func (p *Passerelle) OuvrirFlux(ctx context.Context, boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	c := p.connexion(boitierID)
	if c == nil {
		return nil, ErrHorsLigne
	}
	return c.ouvrirFlux(ctx, o)
}

// inscrire fait de c la connexion du boîtier et rend celle qu'elle remplace.
func (p *Passerelle) inscrire(c *connexion) (ancienne *connexion, crochets []func(int64)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ancienne = p.connexions[c.boitierID]
	p.connexions[c.boitierID] = c
	return ancienne, append([]func(int64){}, p.crochets...)
}

// desinscrire retire c si elle est encore la connexion du boîtier, ou si
// Fermer l'a déjà retirée : dans les deux cas, c'est une vraie déconnexion.
func (p *Passerelle) desinscrire(c *connexion) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c.retiree {
		c.retiree = false
		return true
	}
	if p.connexions[c.boitierID] != c {
		return false
	}
	delete(p.connexions, c.boitierID)
	return true
}
