// Package apptest fournit aux tests des paquets du hub des dépendances
// prêtes : base temporaire migrée, trousseau à clé fixe, faux agents.
package apptest

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/store"
)

// CleTest est la clé maîtresse fixe des tests (32 octets).
var CleTest = []byte("relais-cle-de-test-32-octets-ok!")

// Deps rend des dépendances de test : base SQLite migrée dans un dossier
// temporaire, clé fixe, *FauxAgents (d.Agents.(*apptest.FauxAgents)),
// Cfg.Donnees = t.TempDir(). Tout est fermé à la fin du test.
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
		DB:     db,
		Cles:   cles,
		Agents: NouveauxFauxAgents(),
		Cfg: app.Config{
			Ecoute:         ":8470",
			EcouteAgents:   ":8444",
			Donnees:        donnees,
			URLAgent:       "http://relais-hub:8444/agent/v1",
			TailleMaxEnvoi: 4294967296,
			SourceCle:      "env",
			Cle:            CleTest,
		},
	}
}

// ConnecterComme rend la requête avec l'utilisateur placé dans son contexte,
// comme le ferait le middleware d'authentification.
func ConnecterComme(r *http.Request, u *app.Utilisateur) *http.Request {
	return r.WithContext(app.AvecUtilisateur(r.Context(), u))
}

// Envoi est un message envoyé à un boîtier par FauxAgents.
type Envoi struct {
	BoitierID int64
	Message   agentproto.Message
}

// ErrHorsLigne est rendue par FauxAgents pour un boîtier non connecté.
var ErrHorsLigne = errors.New("boîtier hors ligne")

// FauxAgents implémente app.Agents en mémoire. Les champs exportés se
// règlent avant usage ; pendant qu'un test tourne en parallèle du code
// testé, lire Envoyes par Envois().
type FauxAgents struct {
	mu sync.Mutex

	// Connectes liste les boîtiers en ligne.
	Connectes map[int64]bool
	// Envoyes reçoit tout message passé par Envoyer ou Diffuser.
	Envoyes []Envoi
	// Flux sert OuvrirFlux pour un boîtier en ligne ; nil = refus.
	Flux func(boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error)

	crochets []func(boitierID int64)
}

var _ app.Agents = (*FauxAgents)(nil)

// NouveauxFauxAgents rend des faux agents sans boîtier connecté.
func NouveauxFauxAgents() *FauxAgents {
	return &FauxAgents{Connectes: map[int64]bool{}}
}

// Connecter marque le boîtier en ligne et appelle les crochets SurConnexion,
// comme la passerelle après un bonjour.
func (f *FauxAgents) Connecter(boitierID int64) {
	f.mu.Lock()
	f.Connectes[boitierID] = true
	crochets := append([]func(int64){}, f.crochets...)
	f.mu.Unlock()
	for _, c := range crochets {
		c(boitierID)
	}
}

// Deconnecter marque le boîtier hors ligne.
func (f *FauxAgents) Deconnecter(boitierID int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Connectes, boitierID)
}

// Envois rend une copie des messages envoyés.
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
	f.mu.Unlock()
	if !enLigne {
		return nil, ErrHorsLigne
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
	f.Envoyes = append(f.Envoyes, Envoi{BoitierID: boitierID, Message: m})
	return nil
}

func (f *FauxAgents) Diffuser(m agentproto.Message) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for id, ok := range f.Connectes {
		if ok {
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
