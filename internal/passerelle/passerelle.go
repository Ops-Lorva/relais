// Package passerelle accepts the boxes: pairing through the public API,
// authenticated WebSocket connection, streams to the boxes.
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
	// tailleMaxMessage bounds each message received from a box, text or
	// binary.
	tailleMaxMessage = 512 << 10
	// fileFluxMax is the number of frames waiting to be read on a stream;
	// beyond it, the stream is closed (reason "débordement").
	fileFluxMax = 256
	// fileMessagesMax is the number of a box's messages waiting for their
	// SurMessage hooks; beyond it, the connection is cut.
	fileMessagesMax = 256
	// tailleMaxTrame splits the writes to the box.
	tailleMaxTrame = 32 << 10
	// intervalleVu spaces the updates of boitiers.vu_le.
	intervalleVu = 10 * time.Second
)

// ErrHorsLigne is returned for a box without an agent connection.
var ErrHorsLigne = errors.New("passerelle: boîtier hors ligne")

// Passerelle holds the boxes' connections and implements app.Agents.
type Passerelle struct {
	d *app.Deps

	// maintenant is the clock, replaceable in the tests.
	maintenant func() time.Time
	limiteur   *limiteur

	// Protocol timeouts, reduced in the tests.
	delaiBonjour    time.Duration // bonjour expected after the opening
	delaiInactivite time.Duration // silence tolerated from the box
	delaiEcriture   time.Duration // writing a message to the box
	intervallePing  time.Duration

	mu         sync.Mutex
	connexions map[int64]*connexion
	crochets   []func(boitierID int64)
	messages   map[string][]func(boitierID int64, m agentproto.Message)
	etats      []func(boitierID int64, e agentproto.Etat)
}

var _ app.Agents = (*Passerelle)(nil)

// New returns the hub's gateway.
func New(d *app.Deps) *Passerelle {
	return &Passerelle{
		d:               d,
		maintenant:      time.Now,
		limiteur:        nouveauLimiteur(appairagesParFenetre, fenetreAppairage),
		delaiBonjour:    10 * time.Second,
		delaiInactivite: 90 * time.Second, // three missed etat
		delaiEcriture:   10 * time.Second,
		intervallePing:  20 * time.Second,
		connexions:      map[int64]*connexion{},
		messages:        map[string][]func(int64, agentproto.Message){},
	}
}

// Register mounts POST /api/v1/pairing on the web router.
func (p *Passerelle) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/pairing", p.appairage)
}

// HandlerAgents serves all of /agent/v1: the boxes' WebSocket
// connection, the download of the prepared files, of the signed scripts
// and of the agent's packages, the drop of the local sessions, of the
// captures and of the files produced by the scripts. Each route
// authenticates the box by its token.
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

// depots serves POST /agent/v1/depots: a reported TFTP drop
// (?origine=tftp, without an execution) goes to the configurations, the
// others to the executions' drops.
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

// Diffuser sends the message to all connected boxes, in parallel: a slow
// box does not delay the others. A lite box that does not serve the
// message is skipped.
func (p *Passerelle) Diffuser(m agentproto.Message) int {
	b, err := json.Marshal(m)
	if err != nil {
		return 0
	}
	p.mu.Lock()
	cibles := make([]*connexion, 0, len(p.connexions))
	for _, c := range p.connexions {
		if !c.refuses(m) {
			cibles = append(cibles, c)
		}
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

// SurEtat registers a hook called for each state received (bonjour then
// etat), after its recording, in the read loop: a box's states arrive in
// order; the hook must not block.
func (p *Passerelle) SurEtat(f func(boitierID int64, e agentproto.Etat)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.etats = append(p.etats, f)
}

// signalerEtat calls the SurEtat hooks.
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

// Fermer removes the box's connection at once, then closes it with the
// given reason. The box is offline as soon as it returns.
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

// publier publishes an event of the box on the bus.
func (p *Passerelle) publier(t evenements.Type, boitierID int64, nom string) {
	p.d.Evenements.Publier(evenements.Evenement{
		Type: t, Quand: p.maintenant(), BoitierID: &boitierID, Detail: map[string]string{"nom": nom},
	})
}

// OuvrirFlux opens a stream on the box and waits for its answer. The
// requested channel is ignored: the gateway assigns it.
func (p *Passerelle) OuvrirFlux(ctx context.Context, boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	c := p.connexion(boitierID)
	if c == nil {
		return nil, ErrHorsLigne
	}
	return c.ouvrirFlux(ctx, o)
}

// inscrire makes c the box's connection and returns the one it replaces.
func (p *Passerelle) inscrire(c *connexion) (ancienne *connexion, crochets []func(int64)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ancienne = p.connexions[c.boitierID]
	p.connexions[c.boitierID] = c
	return ancienne, append([]func(int64){}, p.crochets...)
}

// desinscrire removes c if it is still the box's connection, or if Fermer
// has already removed it: in both cases, it is a real disconnection.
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
