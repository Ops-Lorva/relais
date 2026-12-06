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
	"strings"
	"sync"
	"sync/atomic"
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
	// URLs rend les URL du hub à essayer dans l'ordre (tunnel puis
	// secours) ; nil : URLAgent seule.
	URLs        func() []string
	HTTP        *http.Client // nil : client par défaut
	Bonjour     func() agentproto.Bonjour
	Etat        func() agentproto.Etat
	Changements <-chan struct{} // déclenche un etat immédiat
	Fournisseur Fournisseur
	SurReglages func(agentproto.Reglages) error
	// Gestionnaires traitent les autres messages du hub, par type ; une
	// erreur est renvoyée au hub, ErrReconnecter ferme la connexion et en
	// ouvre aussitôt une autre.
	Gestionnaires map[string]func(agentproto.Message) error
	// SurConnecte est appelé après la bienvenue du hub, avec de quoi lui
	// envoyer des messages ; les messages suivants du hub attendent son
	// retour : ce qu'il note précède tout ce que la connexion apporte.
	SurConnecte func(envoyer func(agentproto.Message) error)
	// Retour : connecté par une URL de secours, intervalle entre deux
	// essais des URL préférées ; 0 : 5 min.
	Retour time.Duration
	Log    *log.Logger // nil : journal standard
	// CheminEtat est agent.json : révoqué par le hub, le boîtier le renomme
	// avec les listes reçues (voir Revoquer) ; vide : rien n'est renommé.
	CheminEtat string

	courante atomic.Pointer[session]
	// revocation est fermé par SignalerRevocation.
	revocationCree, revocationFermee sync.Once
	revocation                       chan struct{}
}

// ErrReconnecter, rendue par un gestionnaire, demande une reconnexion
// immédiate (nouvelle configuration du tunnel).
var ErrReconnecter = errors.New("agentclient: reconnexion demandée")

// ErrHorsLigne : aucune connexion au hub n'est ouverte.
var ErrHorsLigne = errors.New("agentclient: hub non connecté")

// ErrRevoque : le hub a révoqué ce boîtier ; Executer la rend pour que
// l'agent repasse en « non provisionné ».
var ErrRevoque = errors.New("agentclient: boîtier révoqué")

// SignalerRevocation : une requête HTTP au hub (dépôt de session,
// fichier) a reçu le refus « revoque » (EstRevoque). Executer coupe la
// connexion ouverte, renomme l'état local et rend ErrRevoque.
func (c *Client) SignalerRevocation() {
	r := c.canalRevocation()
	c.revocationFermee.Do(func() { close(r) })
}

func (c *Client) canalRevocation() chan struct{} {
	c.revocationCree.Do(func() { c.revocation = make(chan struct{}) })
	return c.revocation
}

// EnLigne dit si une connexion au hub est ouverte.
func (c *Client) EnLigne() bool { return c.courante.Load() != nil }

// Envoyer envoie un message au hub sur la connexion courante.
func (c *Client) Envoyer(m agentproto.Message) error {
	s := c.courante.Load()
	if s == nil {
		return ErrHorsLigne
	}
	return s.envoyerMessage(m)
}

const (
	repliMin      = time.Second
	repliMax      = 30 * time.Second
	periodePing   = 20 * time.Second
	periodeEtat   = 30 * time.Second
	delaiEcriture = 10 * time.Second
	tailleLecture = 4096 // sous les 32 Kio par écriture attendus par le hub
	// delaiPrefere borne l'ouverture d'une URL qui a une suivante : un
	// tunnel dont l'UDP ne passe pas ne répond jamais.
	delaiPrefere = 3 * time.Second
	delaiDernier = 15 * time.Second
	retourDefaut = 5 * time.Minute
)

var errJetonRefuse = errors.New("jeton refusé, réappairage nécessaire")

// Executer se connecte au hub et s'y reconnecte (repli de 1 s à 30 s)
// jusqu'à l'annulation de ctx, où il rend nil. Révoqué par le hub, il
// renomme l'état local (Revoquer) et rend ErrRevoque.
func (c *Client) Executer(ctx context.Context) error {
	repli := repliMin
	revocation := c.canalRevocation()
	for {
		select {
		case <-revocation:
			return c.revoquer()
		default:
		}
		connecte, err := c.essayer(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrRevoque) {
			return c.revoquer()
		}
		if connecte {
			repli = repliMin
		}
		if errors.Is(err, ErrReconnecter) {
			continue
		}
		if errors.Is(err, errJetonRefuse) {
			c.logf("%v", err)
		} else if err != nil {
			c.logf("connexion au hub : %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-revocation:
		case <-time.After(repli):
		}
		if !connecte {
			repli = min(repli*2, repliMax)
		}
	}
}

// revoquer renomme l'état local (Revoquer) et rend ErrRevoque.
func (c *Client) revoquer() error {
	if c.CheminEtat != "" {
		if err := Revoquer(c.CheminEtat, time.Now()); err != nil {
			return errors.Join(ErrRevoque, err)
		}
	}
	return ErrRevoque
}

func (c *Client) logf(format string, args ...any) {
	l := c.Log
	if l == nil {
		l = log.Default()
	}
	l.Printf(format, args...)
}

func (c *Client) urls() []string {
	if c.URLs != nil {
		if u := c.URLs(); len(u) > 0 {
			return u
		}
	}
	return []string{c.URLAgent}
}

// essayer ouvre une connexion par la première URL qui répond et la tient.
func (c *Client) essayer(ctx context.Context) (connecte bool, err error) {
	urls := c.urls()
	var erreurs []error
	for i, u := range urls {
		delai := delaiDernier
		if i < len(urls)-1 {
			delai = delaiPrefere
		}
		ws, err := c.ouvrir(ctx, u, delai)
		if errors.Is(err, errJetonRefuse) || errors.Is(err, ErrRevoque) {
			return false, err
		}
		if err != nil {
			erreurs = append(erreurs, err)
			continue
		}
		return true, c.session(ctx, ws, u)
	}
	return false, errors.Join(erreurs...)
}

func (c *Client) ouvrir(ctx context.Context, url string, delai time.Duration) (*websocket.Conn, error) {
	dctx, annulerDial := context.WithTimeout(ctx, delai)
	defer annulerDial()
	ws, res, err := websocket.Dial(dctx, url, &websocket.DialOptions{
		HTTPClient: c.HTTP,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.Jeton}},
	})
	if err != nil {
		if res != nil && res.StatusCode == http.StatusUnauthorized {
			if EstRevoque(res) {
				return nil, ErrRevoque
			}
			return nil, errJetonRefuse
		}
		return nil, err
	}
	return ws, nil
}

// EstRevoque dit si la réponse res est le refus fait à un boîtier
// révoqué : 401 avec {"erreur":"revoque"}. Un autre 401 (jeton inconnu,
// règle de source du tunnel) ne déprovisionne pas le boîtier. Lit le
// corps.
func EstRevoque(res *http.Response) bool {
	if res.StatusCode != http.StatusUnauthorized || res.Body == nil {
		return false
	}
	var e struct {
		Erreur string `json:"erreur"`
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
	return json.Unmarshal(b, &e) == nil && e.Erreur == agentproto.ErreurRevoque
}

// repond dit si url répond à une requête HTTP, quelle que soit la réponse.
// Sans jeton, le hub refuse : rien n'est ouvert.
func (c *Client) repond(ctx context.Context, url string) bool {
	ctx, fin := context.WithTimeout(ctx, delaiPrefere)
	defer fin()
	if strings.HasPrefix(url, "ws") {
		url = "http" + strings.TrimPrefix(url, "ws")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	h := c.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	res, err := h.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return true
}

// session tient une connexion ouverte par url. Toutes les c.Retour, les
// URL que c.URLs place avant elle sont essayées de nouveau : dès que l'une
// répond, la session se termine par ErrReconnecter pour y retourner. La
// liste est relue à chaque fois : le tunnel peut y entrer après la
// connexion (monté de nouveau au retour du DNS).
func (c *Client) session(ctx context.Context, ws *websocket.Conn, url string) error {
	defer ws.CloseNow()
	// Même limite que le hub (512 Kio par message).
	ws.SetReadLimit(512 << 10)

	ctx, annuler := context.WithCancel(ctx)
	defer annuler()
	s := &session{c: c, ws: ws, ctx: ctx, flux: map[uint32]agentproto.Flux{}}
	defer s.fermerTout()
	c.courante.Store(s)
	defer c.courante.CompareAndSwap(s, nil)

	if err := s.envoyer(agentproto.TBonjour, c.Bonjour()); err != nil {
		return err
	}
	finLecture := make(chan error, 1)
	go func() { finLecture <- s.lire() }()
	// La lecture finit avant que session ne rende la main : aucun
	// gestionnaire n'écrit plus dans l'état du boîtier après l'arrêt ou
	// la révocation (Revoquer renomme alors ces fichiers).
	lue := false
	defer func() {
		if !lue {
			annuler()
			s.fermerTout()
			ws.CloseNow()
			<-finLecture
		}
	}()

	ping := time.NewTicker(periodePing)
	defer ping.Stop()
	etat := time.NewTicker(periodeEtat)
	defer etat.Stop()
	periode := c.Retour
	if periode <= 0 {
		periode = retourDefaut
	}
	retour := time.NewTicker(periode)
	defer retour.Stop()
	revocation := c.canalRevocation()
	for {
		select {
		case <-ctx.Done():
			ws.Close(websocket.StatusGoingAway, "arrêt de l'agent")
			return nil
		case <-revocation:
			ws.CloseNow()
			return ErrRevoque
		case err := <-finLecture:
			lue = true
			return err
		case <-retour.C:
			for _, u := range c.preferees(url) {
				if c.repond(ctx, u) {
					ws.Close(websocket.StatusGoingAway, "retour au tunnel")
					return ErrReconnecter
				}
			}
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
				return err
			}
		case <-c.Changements:
			if err := s.envoyer(agentproto.TEtat, c.Etat()); err != nil {
				return err
			}
		}
	}
}

// preferees rend les URL que c.URLs place avant url.
func (c *Client) preferees(url string) []string {
	urls := c.urls()
	for i, u := range urls {
		if u == url {
			return urls[:i]
		}
	}
	return urls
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
	return s.envoyerMessage(m)
}

func (s *session) envoyerMessage(m agentproto.Message) error {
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
		if err := s.traiter(m); err != nil {
			return err
		}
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

// traiter traite un message du hub ; seule ErrReconnecter est rendue.
func (s *session) traiter(m agentproto.Message) error {
	switch m.Type {
	case agentproto.TBienvenue:
		var b agentproto.Bienvenue
		if m.Lire(&b) == nil {
			s.c.logf("connecté au hub : boîtier %d (%s)", b.BoitierID, b.Nom)
		}
		if s.c.SurConnecte != nil {
			s.c.SurConnecte(s.envoyerMessage)
		}
	case agentproto.TReglages:
		var r agentproto.Reglages
		if err := m.Lire(&r); err != nil {
			s.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: m.Type, Message: err.Error()})
			return nil
		}
		if s.c.SurReglages != nil {
			if err := s.c.SurReglages(r); err != nil {
				s.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: m.Type, Message: err.Error()})
				return nil
			}
		}
		s.envoyer(agentproto.TReglagesOK, agentproto.ReglagesOK{Version: r.Version})
	case agentproto.TFluxOuvrir:
		var o agentproto.OuvrirFlux
		if err := m.Lire(&o); err != nil {
			s.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: m.Type, Message: err.Error()})
			return nil
		}
		s.ouvrir(o)
	case agentproto.TFluxFermer:
		var fc agentproto.FluxCanal
		if m.Lire(&fc) != nil {
			return nil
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
	default:
		g := s.c.Gestionnaires[m.Type]
		if g == nil {
			return nil
		}
		err := g(m)
		if errors.Is(err, ErrReconnecter) {
			// La session ferme la connexion : un Close ici attendrait la
			// réponse du hub que cette même goroutine doit lire.
			return err
		}
		if err != nil {
			s.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: m.Type, Message: err.Error()})
		}
	}
	return nil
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
		return agentproto.RaisonFinFlux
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
