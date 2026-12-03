// Package agentclient relie l'agent du boîtier au hub : appairage,
// connexion WebSocket authentifiée, messages de contrôle et flux de
// terminal multiplexés. Référence : docs/protocole-agent.md.
package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Fournisseur ouvre les flux demandés par le hub. L'erreur rendue sert
// de raison au refus (flux.ferme).
type Fournisseur interface {
	Ouvrir(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error)
}

// Client tient la connexion du boîtier au hub.
type Client struct {
	URLAgent, Jeton string
	Bonjour         func() agentproto.Bonjour
	Etat            func() agentproto.Etat
	Changements     <-chan struct{} // déclenche un etat immédiat
	Fournisseur     Fournisseur
	SurReglages     func(agentproto.Reglages) error
	Log             *log.Logger // nil : journal standard
}

const (
	repliMin      = time.Second
	repliMax      = 30 * time.Second
	periodePing   = 20 * time.Second
	periodeEtat   = 30 * time.Second
	delaiEcriture = 10 * time.Second
	tailleLecture = 4096 // sous les 32 Kio par écriture attendus par le hub
)

var errJetonRefuse = errors.New("jeton refusé, réappairage nécessaire")

// Executer se connecte au hub et s'y reconnecte (repli de 1 s à 30 s)
// jusqu'à l'annulation de ctx, où il rend nil.
func (c *Client) Executer(ctx context.Context) error {
	repli := repliMin
	for {
		connecte, err := c.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if connecte {
			repli = repliMin
		}
		if errors.Is(err, errJetonRefuse) {
			c.logf("%v", err)
		} else if err != nil {
			c.logf("connexion au hub : %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(repli):
		}
		if !connecte {
			repli = min(repli*2, repliMax)
		}
	}
}

func (c *Client) logf(format string, args ...any) {
	l := c.Log
	if l == nil {
		l = log.Default()
	}
	l.Printf(format, args...)
}

// session tient une connexion ; connecte dit si le WebSocket s'est ouvert.
func (c *Client) session(ctx context.Context) (connecte bool, err error) {
	dctx, annulerDial := context.WithTimeout(ctx, 15*time.Second)
	ws, res, err := websocket.Dial(dctx, c.URLAgent, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.Jeton}},
	})
	annulerDial()
	if err != nil {
		if res != nil && res.StatusCode == http.StatusUnauthorized {
			return false, errJetonRefuse
		}
		return false, err
	}
	defer ws.CloseNow()
	// Même limite que le hub (512 Kio par message).
	ws.SetReadLimit(512 << 10)

	ctx, annuler := context.WithCancel(ctx)
	defer annuler()
	s := &session{c: c, ws: ws, ctx: ctx, flux: map[uint32]agentproto.Flux{}}
	defer s.fermerTout()

	if err := s.envoyer(agentproto.TBonjour, c.Bonjour()); err != nil {
		return true, err
	}
	finLecture := make(chan error, 1)
	go func() { finLecture <- s.lire() }()

	ping := time.NewTicker(periodePing)
	defer ping.Stop()
	etat := time.NewTicker(periodeEtat)
	defer etat.Stop()
	for {
		select {
		case <-ctx.Done():
			ws.Close(websocket.StatusGoingAway, "arrêt de l'agent")
			return true, nil
		case err := <-finLecture:
			return true, err
		case <-ping.C:
			go func() {
				pctx, fin := context.WithTimeout(ctx, periodePing)
				defer fin()
				if err := ws.Ping(pctx); err != nil && ctx.Err() == nil {
					ws.Close(websocket.StatusGoingAway, "ping sans réponse")
				}
			}()
		case <-etat.C:
			if err := s.envoyer(agentproto.TEtat, c.Etat()); err != nil {
				return true, err
			}
		case <-c.Changements:
			if err := s.envoyer(agentproto.TEtat, c.Etat()); err != nil {
				return true, err
			}
		}
	}
}

type session struct {
	c   *Client
	ws  *websocket.Conn
	ctx context.Context

	mu   sync.Mutex
	flux map[uint32]agentproto.Flux
}

func (s *session) envoyer(typ string, v any) error {
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		return err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, fin := context.WithTimeout(s.ctx, delaiEcriture)
	defer fin()
	return s.ws.Write(ctx, websocket.MessageText, b)
}

// lire traite les trames du hub jusqu'à la fin de la connexion.
func (s *session) lire() error {
	for {
		typ, b, err := s.ws.Read(s.ctx)
		if err != nil {
			return err
		}
		if typ == websocket.MessageBinary {
			s.donnees(b)
			continue
		}
		var m agentproto.Message
		if err := json.Unmarshal(b, &m); err != nil {
			s.c.logf("message du hub illisible : %v", err)
			continue
		}
		s.traiter(m)
	}
}

func (s *session) donnees(b []byte) {
	canal, p, err := agentproto.DecoderTrame(b)
	if err != nil {
		return
	}
	s.mu.Lock()
	f := s.flux[canal]
	s.mu.Unlock()
	if f == nil {
		return
	}
	if _, err := f.Write(p); err != nil {
		s.terminer(canal, f, err)
	}
}

func (s *session) traiter(m agentproto.Message) {
	switch m.Type {
	case agentproto.TBienvenue:
		var b agentproto.Bienvenue
		if m.Lire(&b) == nil {
			s.c.logf("connecté au hub : boîtier %d (%s)", b.BoitierID, b.Nom)
		}
	case agentproto.TReglages:
		var r agentproto.Reglages
		if err := m.Lire(&r); err != nil {
			s.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: m.Type, Message: err.Error()})
			return
		}
		if s.c.SurReglages != nil {
			if err := s.c.SurReglages(r); err != nil {
				s.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: m.Type, Message: err.Error()})
				return
			}
		}
		s.envoyer(agentproto.TReglagesOK, agentproto.ReglagesOK{Version: r.Version})
	case agentproto.TFluxOuvrir:
		var o agentproto.OuvrirFlux
		if err := m.Lire(&o); err != nil {
			s.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: m.Type, Message: err.Error()})
			return
		}
		s.ouvrir(o)
	case agentproto.TFluxFermer:
		var fc agentproto.FluxCanal
		if m.Lire(&fc) != nil {
			return
		}
		s.mu.Lock()
		f := s.flux[fc.Canal]
		delete(s.flux, fc.Canal)
		s.mu.Unlock()
		if f != nil {
			f.Close()
		}
	case agentproto.TFluxTaille:
		var ft agentproto.FluxTaille
		if m.Lire(&ft) == nil {
			if f := s.trouver(ft.Canal); f != nil {
				f.Taille(ft.Cols, ft.Lignes)
			}
		}
	case agentproto.TFluxBreak:
		var fc agentproto.FluxCanal
		if m.Lire(&fc) == nil {
			if f := s.trouver(fc.Canal); f != nil {
				f.Break()
			}
		}
	}
}

func (s *session) trouver(canal uint32) agentproto.Flux {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flux[canal]
}

func (s *session) ouvrir(o agentproto.OuvrirFlux) {
	s.mu.Lock()
	_, pris := s.flux[o.Canal]
	s.mu.Unlock()
	if pris {
		s.envoyer(agentproto.TFluxFerme, agentproto.FluxFerme{Canal: o.Canal, Raison: "canal déjà ouvert"})
		return
	}
	if s.c.Fournisseur == nil {
		s.envoyer(agentproto.TFluxFerme, agentproto.FluxFerme{Canal: o.Canal, Raison: "port inconnu"})
		return
	}
	f, err := s.c.Fournisseur.Ouvrir(s.ctx, o)
	if err != nil {
		s.envoyer(agentproto.TFluxFerme, agentproto.FluxFerme{Canal: o.Canal, Raison: err.Error()})
		return
	}
	s.mu.Lock()
	s.flux[o.Canal] = f
	s.mu.Unlock()
	if err := s.envoyer(agentproto.TFluxOuvert, agentproto.FluxCanal{Canal: o.Canal}); err != nil {
		s.terminer(o.Canal, f, err)
		return
	}
	go s.pomper(o.Canal, f)
}

// pomper relaie ce que le port renvoie vers le hub.
func (s *session) pomper(canal uint32, f agentproto.Flux) {
	buf := make([]byte, tailleLecture)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			ctx, fin := context.WithTimeout(s.ctx, delaiEcriture)
			werr := s.ws.Write(ctx, websocket.MessageBinary, agentproto.EncoderTrame(canal, buf[:n]))
			fin()
			if werr != nil {
				s.terminer(canal, f, werr)
				return
			}
		}
		if err != nil {
			s.terminer(canal, f, err)
			return
		}
	}
}

// terminer ferme un flux fini côté boîtier et le signale au hub, sauf si
// le hub l'a déjà fermé.
func (s *session) terminer(canal uint32, f agentproto.Flux, cause error) {
	s.mu.Lock()
	actuel, ok := s.flux[canal]
	if ok && actuel == f {
		delete(s.flux, canal)
	}
	s.mu.Unlock()
	f.Close()
	if !ok || actuel != f {
		return
	}
	s.envoyer(agentproto.TFluxFerme, agentproto.FluxFerme{Canal: canal, Raison: raison(f, cause)})
}

func raison(f agentproto.Flux, cause error) string {
	if r, ok := f.(interface{ Raison() string }); ok && r.Raison() != "" {
		return r.Raison()
	}
	if errors.Is(cause, io.EOF) {
		return "fin du flux"
	}
	return cause.Error()
}

func (s *session) fermerTout() {
	s.mu.Lock()
	flux := s.flux
	s.flux = map[uint32]agentproto.Flux{}
	s.mu.Unlock()
	for _, f := range flux {
		f.Close()
	}
}
