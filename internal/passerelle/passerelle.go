// Package passerelle accepte les boîtiers : appairage par l'API publique,
// connexion WebSocket authentifiée, flux vers les boîtiers.
package passerelle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

const (
	// tailleMaxMessage borne chaque message reçu d'un boîtier, texte ou binaire.
	tailleMaxMessage = 512 << 10
	// fileFluxMax est le nombre de trames en attente de lecture sur un flux ;
	// au-delà, le flux est fermé (raison « débordement »).
	fileFluxMax = 256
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
	}
}

// Register monte POST /api/v1/pairing sur le routeur web.
func (p *Passerelle) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/pairing", p.appairage)
}

// HandlerAgents sert GET /agent/v1, sur le port des agents.
func (p *Passerelle) HandlerAgents() http.Handler {
	return http.HandlerFunc(p.servirAgent)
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

// desinscrire retire c si elle est encore la connexion du boîtier.
func (p *Passerelle) desinscrire(c *connexion) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.connexions[c.boitierID] != c {
		return false
	}
	delete(p.connexions, c.boitierID)
	return true
}
