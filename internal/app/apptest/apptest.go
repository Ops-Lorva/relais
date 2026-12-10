// Package apptest provides the tests of the hub packages with ready-made
// dependencies: migrated temporary database, fixed-key keyring, fake agents.
package apptest

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
)

// CleTest is the fixed master key of the tests (32 bytes).
var CleTest = []byte("relais-cle-de-test-32-octets-ok!")

// Deps returns test dependencies: SQLite database migrated in a temporary
// folder, fixed key, *FauxAgents (d.Agents.(*apptest.FauxAgents)),
// Cfg.Donnees = t.TempDir(), real event bus, inactive *FauxTunnel
// (d.Tunnel.(*apptest.FauxTunnel)). Everything is closed at the end of the test.
func Deps(t *testing.T) *app.Deps {
	t.Helper()
	donnees := t.TempDir()
	db, err := store.Ouvrir(context.Background(), filepath.Join(t.TempDir(), "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cles, err := chiffrement.NouveauTrousseau(CleTest)
	if err != nil {
		t.Fatal(err)
	}
	return &app.Deps{
		DB:         db,
		Cles:       cles,
		Agents:     NouveauxFauxAgents(),
		Evenements: evenements.NouveauBus(),
		Tunnel:     NouveauFauxTunnel(),
		Cfg: app.Config{
			Ecoute:         ":8470",
			EcouteAgents:   ":8444",
			Donnees:        donnees,
			URLAgent:       "http://relais-hub:8444/agent/v1",
			TailleMaxEnvoi: 4294967296,
			WGPort:         51820,
			SourceCle:      "env",
			Cle:            CleTest,
		},
	}
}

// ConnecterComme returns the request with the user placed in its context,
// as the authentication middleware would.
func ConnecterComme(r *http.Request, u *app.Utilisateur) *http.Request {
	return r.WithContext(app.AvecUtilisateur(r.Context(), u))
}

// Envoi is a message sent to a box by FauxAgents.
type Envoi struct {
	BoitierID int64
	Message   agentproto.Message
}

// ErrHorsLigne is returned by FauxAgents for a box that is not connected.
var ErrHorsLigne = errors.New("boîtier hors ligne")

// FauxAgents implements app.Agents in memory. The exported fields are set
// before use; while a test runs in parallel with the code under test,
// read Envoyes through Envois().
type FauxAgents struct {
	mu sync.Mutex

	// Connectes lists the online boxes.
	Connectes map[int64]bool
	// Envoyes receives every message passed through Envoyer or Diffuser.
	Envoyes []Envoi
	// Flux serves OuvrirFlux for an online box; nil = refusal.
	Flux func(boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error)
	// Messages receives the SurMessage hooks, by type (see Recevoir).
	Messages map[string][]func(boitierID int64, m agentproto.Message)
	// Fermes lists the boxes passed to Fermer.
	Fermes []int64
	// Adresses serves Adresse for an online box.
	Adresses map[int64]netip.Addr
	// ParTunnel serves ViaTunnel for an online box; when absent, fallback.
	ParTunnel map[int64]bool
	// LiteBoxes lists the lite boxes, online or not (see SetLite); Envoyer,
	// Diffuser and OuvrirFlux apply app.LiteRefuses to them, as the gateway
	// does.
	LiteBoxes map[int64]bool
	// LiteCaps serves Capabilities for an online lite box.
	LiteCaps map[int64][]string

	crochets []func(boitierID int64)
	etats    []func(boitierID int64, e agentproto.Etat)
}

var _ app.Agents = (*FauxAgents)(nil)

// NouveauxFauxAgents returns fake agents with no box connected.
func NouveauxFauxAgents() *FauxAgents {
	return &FauxAgents{
		Connectes: map[int64]bool{},
		Messages:  map[string][]func(int64, agentproto.Message){},
		Adresses:  map[int64]netip.Addr{},
		ParTunnel: map[int64]bool{},
		LiteBoxes: map[int64]bool{},
		LiteCaps:  map[int64][]string{},
	}
}

// SetLite marks the box lite, announcing caps.
func (f *FauxAgents) SetLite(boitierID int64, caps ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LiteBoxes[boitierID] = true
	f.LiteCaps[boitierID] = caps
}

func (f *FauxAgents) Lite(boitierID int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.LiteBoxes[boitierID]
}

func (f *FauxAgents) Capabilities(boitierID int64) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.Connectes[boitierID] || !f.LiteBoxes[boitierID] {
		return nil
	}
	return append([]string(nil), f.LiteCaps[boitierID]...)
}

// Connecter marks the box online and calls the SurConnexion hooks, as the
// gateway does after a hello.
func (f *FauxAgents) Connecter(boitierID int64) {
	f.mu.Lock()
	f.Connectes[boitierID] = true
	crochets := append([]func(int64){}, f.crochets...)
	f.mu.Unlock()
	for _, c := range crochets {
		c(boitierID)
	}
}

// Deconnecter marks the box offline.
func (f *FauxAgents) Deconnecter(boitierID int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Connectes, boitierID)
}

// Envois returns a copy of the messages sent.
func (f *FauxAgents) Envois() []Envoi {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Envoi(nil), f.Envoyes...)
}

func (f *FauxAgents) EnLigne(boitierID int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Connectes[boitierID]
}

func (f *FauxAgents) OuvrirFlux(ctx context.Context, boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	f.mu.Lock()
	enLigne, ouvrir := f.Connectes[boitierID], f.Flux
	refused := f.LiteBoxes[boitierID] && app.LiteStreamRefused(o, f.LiteCaps[boitierID])
	f.mu.Unlock()
	if !enLigne {
		return nil, ErrHorsLigne
	}
	if refused {
		return nil, agentproto.ErrLiteRefused
	}
	if ouvrir == nil {
		return nil, errors.New("apptest: FauxAgents.Flux non défini")
	}
	return ouvrir(boitierID, o)
}

func (f *FauxAgents) Envoyer(boitierID int64, m agentproto.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.Connectes[boitierID] {
		return ErrHorsLigne
	}
	if f.LiteBoxes[boitierID] && app.LiteRefuses(m, f.LiteCaps[boitierID]) {
		return agentproto.ErrLiteRefused
	}
	f.Envoyes = append(f.Envoyes, Envoi{BoitierID: boitierID, Message: m})
	return nil
}

func (f *FauxAgents) Diffuser(m agentproto.Message) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for id, ok := range f.Connectes {
		if ok && !(f.LiteBoxes[id] && app.LiteRefuses(m, f.LiteCaps[id])) {
			f.Envoyes = append(f.Envoyes, Envoi{BoitierID: id, Message: m})
			n++
		}
	}
	return n
}

func (f *FauxAgents) SurConnexion(c func(boitierID int64)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.crochets = append(f.crochets, c)
}

func (f *FauxAgents) SurMessage(t string, c func(boitierID int64, m agentproto.Message)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Messages[t] = append(f.Messages[t], c)
}

func (f *FauxAgents) SurEtat(c func(boitierID int64, e agentproto.Etat)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.etats = append(f.etats, c)
}

// RecevoirEtat calls, in the test goroutine, the SurEtat hooks, as the
// gateway does on receiving a state from the box.
func (f *FauxAgents) RecevoirEtat(boitierID int64, e agentproto.Etat) {
	f.mu.Lock()
	crochets := append([]func(int64, agentproto.Etat){}, f.etats...)
	f.mu.Unlock()
	for _, c := range crochets {
		c(boitierID, e)
	}
}

// Recevoir calls, in the test goroutine, the SurMessage hooks for the
// type of m, as the gateway does on receiving a message from the box.
func (f *FauxAgents) Recevoir(boitierID int64, m agentproto.Message) {
	f.mu.Lock()
	crochets := append([]func(int64, agentproto.Message){}, f.Messages[m.Type]...)
	f.mu.Unlock()
	for _, c := range crochets {
		c(boitierID, m)
	}
}

func (f *FauxAgents) Fermer(boitierID int64, raison string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Fermes = append(f.Fermes, boitierID)
	delete(f.Connectes, boitierID)
}

func (f *FauxAgents) Adresse(boitierID int64) netip.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.Connectes[boitierID] {
		return netip.Addr{}
	}
	return f.Adresses[boitierID]
}

func (f *FauxAgents) ViaTunnel(boitierID int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Connectes[boitierID] && f.ParTunnel[boitierID]
}

// FauxTunnel implements app.Tunnel in memory: inactive by default, it
// records the peers added and removed and assigns addresses sequentially
// starting from Prochaine.
type FauxTunnel struct {
	mu sync.Mutex

	EstActif bool
	// Prochaine is the next address returned by AttribuerIP.
	Prochaine netip.Addr
	// Pairs: box → IP of the declared peers; Retires: peers removed.
	Pairs   map[int64]netip.Addr
	Retires []int64
	// Configs serves ConfigBoitier; absent → error.
	Configs map[int64]agentproto.Tunnel
}

var _ app.Tunnel = (*FauxTunnel)(nil)

// NouveauFauxTunnel returns an inactive fake tunnel, addresses starting at 10.77.0.2.
func NouveauFauxTunnel() *FauxTunnel {
	return &FauxTunnel{
		Prochaine: netip.MustParseAddr("10.77.0.2"),
		Pairs:     map[int64]netip.Addr{},
		Configs:   map[int64]agentproto.Tunnel{},
	}
}

func (f *FauxTunnel) Actif() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.EstActif
}

func (f *FauxTunnel) AttribuerIP(ctx context.Context, tx *sql.Tx) (netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ip := f.Prochaine
	f.Prochaine = ip.Next()
	return ip, nil
}

func (f *FauxTunnel) AjouterPair(ctx context.Context, boitierID int64, cle string, ip netip.Addr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Pairs[boitierID] = ip
	return nil
}

func (f *FauxTunnel) RetirerPair(ctx context.Context, boitierID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Pairs, boitierID)
	f.Retires = append(f.Retires, boitierID)
	return nil
}

// ErrSansConfig is returned by FauxTunnel.ConfigBoitier for a box absent
// from Configs.
var ErrSansConfig = errors.New("apptest: pas de configuration de tunnel")

func (f *FauxTunnel) ConfigBoitier(ctx context.Context, boitierID int64) (agentproto.Tunnel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.Configs[boitierID]
	if !ok {
		return agentproto.Tunnel{}, ErrSansConfig
	}
	return c, nil
}
