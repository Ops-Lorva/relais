package passerelle

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// catalogues traduisent les actions écrites au journal par la passerelle.
//
//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// connexion est le lien WebSocket d'un boîtier authentifié.
type connexion struct {
	p         *Passerelle
	ws        *websocket.Conn
	boitierID int64
	nom       string
	adresse   netip.Addr // IP source de la connexion
	viaTunnel bool       // arrivée par le tunnel, pas par l'URL publique

	// retiree est posé par Passerelle.Fermer, sous p.mu.
	retiree bool

	ctx     context.Context
	annuler context.CancelFunc

	// vu n'est lu et écrit que par la boucle de lecture.
	vu time.Time

	// messages porte, dans l'ordre d'arrivée, les messages destinés aux
	// crochets SurMessage vers un unique consommateur : la sortie d'une
	// exécution passe avant sa fin. sature (boucle de lecture seule) est posé
	// quand la file a débordé.
	messages chan messageRecu
	sature   bool

	mu            sync.Mutex
	ferme         bool
	flux          map[uint32]*flux
	prochainCanal uint32
}

// servirAgent authentifie le boîtier par son jeton, avant toute ouverture
// du WebSocket, puis tient la connexion jusqu'à sa fin.
func (p *Passerelle) servirAgent(w http.ResponseWriter, r *http.Request) {
	jeton, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || jeton == "" || len(jeton) > 256 {
		refuserJeton(w)
		return
	}
	var id int64
	var nom, ip, cible string
	var revoque bool
	err := p.d.DB.QueryRowContext(r.Context(),
		`SELECT id, nom, IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, ''), revoque_le IS NOT NULL FROM boitiers WHERE jeton_hash = ?`,
		store.HashJeton(jeton)).Scan(&id, &nom, &ip, &cible, &revoque)
	if errors.Is(err, sql.ErrNoRows) {
		refuserJeton(w)
		return
	}
	if err != nil {
		log.Printf("passerelle: authentification d'un boîtier : %v", err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return
	}
	if revoque {
		agentproto.RefuserRevoque(w)
		return
	}
	// Par le tunnel, RemoteAddr est l'adresse de tunnel du pair : elle doit
	// être celle du boîtier du jeton.
	adresse, admise := tunnel.SourceAdmise(r.Context(), r.RemoteAddr, ip, cible)
	if !admise {
		if err := journal.Ecrire(r.Context(), p.d.DB, nil, nom, &id, "gateway.audit.tunnel_source_refused", adresse.String()); err != nil {
			log.Printf("passerelle: journal : %v", err)
		}
		refuserJeton(w)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // Accept a déjà répondu
	}
	ws.SetReadLimit(tailleMaxMessage)
	ctx, annuler := context.WithCancel(r.Context())
	c := &connexion{
		p: p, ws: ws, boitierID: id, nom: nom, adresse: adresse, viaTunnel: tunnel.ViaTunnel(r.Context()),
		ctx: ctx, annuler: annuler,
		flux:     map[uint32]*flux{},
		messages: make(chan messageRecu, fileMessagesMax),
	}
	defer c.fin()
	c.executer()
}

func refuserJeton(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "jeton refusé", http.StatusUnauthorized)
}

// executer attend bonjour, inscrit la connexion, puis lit jusqu'à la fin.
func (c *connexion) executer() {
	p := c.p
	bonjour, ok := c.attendreBonjour()
	if !ok {
		return
	}
	c.vu = p.maintenant()
	if err := p.majBonjour(c.ctx, c.boitierID, bonjour, c.vu.Unix()); err != nil {
		log.Printf("passerelle: bonjour de %s : %v", c.nom, err)
		c.ws.Close(websocket.StatusInternalError, "erreur interne")
		return
	}
	p.signalerEtat(c.boitierID, bonjour.Etat)

	ancienne, crochets := p.inscrire(c)
	if ancienne != nil {
		go ancienne.ws.Close(websocket.StatusNormalClosure, "connexion remplacée")
	}
	m, _ := agentproto.Nouveau(agentproto.TBienvenue, agentproto.Bienvenue{
		BoitierID: c.boitierID, Nom: c.nom, Heure: p.maintenant().Unix(),
	})
	if err := c.envoyer(m); err != nil {
		return
	}
	if err := journal.Ecrire(c.ctx, p.d.DB, nil, c.nom, &c.boitierID, "gateway.audit.connected", bonjour.VersionAgent); err != nil {
		log.Printf("passerelle: journal : %v", err)
	}
	p.publier(evenements.BoitierEnLigne, c.boitierID, c.nom)
	// Hors de la boucle de lecture : un crochet peut ouvrir un flux, dont la
	// réponse doit être lue.
	go func() {
		for _, f := range crochets {
			f(c.boitierID)
		}
	}()

	go c.pinger()
	go c.traiterMessages()
	c.lire()
	// Le consommateur finit la file puis s'arrête.
	close(c.messages)
}

func (c *connexion) attendreBonjour() (agentproto.Bonjour, bool) {
	var b agentproto.Bonjour
	ctx, annuler := context.WithTimeout(c.ctx, c.p.delaiBonjour)
	defer annuler()
	typ, donnees, err := c.ws.Read(ctx)
	if err != nil {
		return b, false
	}
	var m agentproto.Message
	if typ != websocket.MessageText || json.Unmarshal(donnees, &m) != nil || m.Type != agentproto.TBonjour || m.Lire(&b) != nil {
		c.ws.Close(websocket.StatusPolicyViolation, "bonjour attendu")
		return b, false
	}
	if b.VersionProto != agentproto.VersionProto {
		c.ws.Close(websocket.StatusPolicyViolation, "version de protocole non prise en charge")
		return b, false
	}
	return b, true
}

// lire traite les messages du boîtier. Un silence plus long que
// delaiInactivite ferme la connexion.
func (c *connexion) lire() {
	for {
		ctx, annuler := context.WithTimeout(c.ctx, c.p.delaiInactivite)
		typ, donnees, err := c.ws.Read(ctx)
		annuler()
		if err != nil {
			return
		}
		c.toucher()
		if typ == websocket.MessageBinary {
			c.recevoirTrame(donnees)
			continue
		}
		var m agentproto.Message
		if err := json.Unmarshal(donnees, &m); err != nil {
			c.ws.Close(websocket.StatusPolicyViolation, "message illisible")
			return
		}
		c.recevoir(m)
	}
}

func (c *connexion) recevoir(m agentproto.Message) {
	p := c.p
	switch m.Type {
	case agentproto.TEtat:
		var e agentproto.Etat
		if err := m.Lire(&e); err != nil {
			log.Printf("passerelle: etat illisible de %s : %v", c.nom, err)
			return
		}
		if err := p.majEtat(c.ctx, c.boitierID, e); err != nil {
			log.Printf("passerelle: etat de %s : %v", c.nom, err)
			return
		}
		p.signalerEtat(c.boitierID, e)
	case agentproto.TFluxOuvert:
		var fc agentproto.FluxCanal
		if m.Lire(&fc) == nil {
			if f := c.fluxDe(fc.Canal); f != nil {
				f.accepter()
			}
		}
	case agentproto.TFluxFerme:
		var ff agentproto.FluxFerme
		if m.Lire(&ff) == nil {
			if f := c.retirerFlux(ff.Canal); f != nil {
				f.terminer(ff.Raison)
			}
		}
	case agentproto.TReglagesOK:
		var ok agentproto.ReglagesOK
		if m.Lire(&ok) == nil {
			if _, err := p.d.DB.ExecContext(c.ctx, `UPDATE boitiers SET reglages_version = ? WHERE id = ?`, ok.Version, c.boitierID); err != nil {
				log.Printf("passerelle: reglages.ok de %s : %v", c.nom, err)
			}
		}
	case agentproto.TErreur:
		var e agentproto.Erreur
		m.Lire(&e)
		log.Printf("passerelle: erreur signalée par %s (%.64s) : %.256s", c.nom, e.Ref, e.Message)
		// Aussi aux crochets : certaines erreurs se montrent sur la fiche.
		c.confier(m)
	default:
		// Les autres types vont aux crochets SurMessage, hors de la boucle
		// de lecture ; sans crochet, ils sont ignorés : un agent plus récent
		// reste accepté.
		c.confier(m)
	}
}

// messageRecu est un message en attente de ses crochets.
type messageRecu struct {
	m        agentproto.Message
	crochets []func(int64, agentproto.Message)
}

// confier met m dans la file des crochets, sans attendre : une file pleine
// coupe la connexion, le boîtier se reconnecte et se resynchronise.
func (c *connexion) confier(m agentproto.Message) {
	crochets := c.p.crochetsMessage(m.Type)
	if len(crochets) == 0 || c.sature {
		return
	}
	select {
	case c.messages <- messageRecu{m: m, crochets: crochets}:
	default:
		c.sature = true
		log.Printf("passerelle: %d messages de %s en attente, connexion coupée", fileMessagesMax, c.nom)
		go c.ws.Close(websocket.StatusTryAgainLater, "hub saturé")
	}
}

// traiterMessages appelle les crochets SurMessage dans l'ordre d'arrivée,
// jusqu'à la fermeture de la file en fin de lecture.
func (c *connexion) traiterMessages() {
	for r := range c.messages {
		for _, f := range r.crochets {
			f(c.boitierID, r.m)
		}
	}
}

func (c *connexion) recevoirTrame(b []byte) {
	canal, charge, err := agentproto.DecoderTrame(b)
	if err != nil {
		return
	}
	if f := c.fluxDe(canal); f != nil {
		f.livrer(charge)
	}
}

// toucher met à jour vu_le, au plus toutes les intervalleVu.
func (c *connexion) toucher() {
	maintenant := c.p.maintenant()
	if maintenant.Sub(c.vu) < intervalleVu {
		return
	}
	c.vu = maintenant
	if _, err := c.p.d.DB.ExecContext(c.ctx, `UPDATE boitiers SET vu_le = ? WHERE id = ?`, maintenant.Unix(), c.boitierID); err != nil {
		log.Printf("passerelle: vu_le de %s : %v", c.nom, err)
	}
}

func (c *connexion) pinger() {
	t := time.NewTicker(c.p.intervallePing)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			ctx, annuler := context.WithTimeout(c.ctx, c.p.delaiEcriture)
			err := c.ws.Ping(ctx)
			annuler()
			if err != nil {
				c.ws.CloseNow()
				return
			}
		}
	}
}

// fin ferme les flux et retire la connexion, si elle n'a pas été remplacée.
func (c *connexion) fin() {
	c.annuler()
	c.ws.CloseNow()

	c.mu.Lock()
	c.ferme = true
	ouverts := c.flux
	c.flux = map[uint32]*flux{}
	c.mu.Unlock()
	for _, f := range ouverts {
		f.terminer("boîtier déconnecté")
	}

	if !c.p.desinscrire(c) {
		return
	}
	// c.ctx est annulé : les écritures finales passent par un contexte neuf.
	ctx, annuler := context.WithTimeout(context.Background(), 5*time.Second)
	defer annuler()
	if _, err := c.p.d.DB.ExecContext(ctx, `UPDATE boitiers SET vu_le = ? WHERE id = ?`, c.p.maintenant().Unix(), c.boitierID); err != nil {
		log.Printf("passerelle: vu_le de %s : %v", c.nom, err)
	}
	if err := journal.Ecrire(ctx, c.p.d.DB, nil, c.nom, &c.boitierID, "gateway.audit.disconnected", ""); err != nil {
		log.Printf("passerelle: journal : %v", err)
	}
	c.p.publier(evenements.BoitierHorsLigne, c.boitierID, c.nom)
}

func (c *connexion) envoyer(m agentproto.Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.ecrireTexte(b)
}

// ecrireTexte et ecrireTrame bornent chaque écriture à delaiEcriture : un
// boîtier qui ne lit plus est déconnecté, il ne bloque pas le hub.
func (c *connexion) ecrireTexte(b []byte) error {
	ctx, annuler := context.WithTimeout(c.ctx, c.p.delaiEcriture)
	defer annuler()
	return c.ws.Write(ctx, websocket.MessageText, b)
}

func (c *connexion) ecrireTrame(canal uint32, p []byte) error {
	ctx, annuler := context.WithTimeout(c.ctx, c.p.delaiEcriture)
	defer annuler()
	return c.ws.Write(ctx, websocket.MessageBinary, agentproto.EncoderTrame(canal, p))
}

func (c *connexion) fluxDe(canal uint32) *flux {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.flux[canal]
}

func (c *connexion) retirerFlux(canal uint32) *flux {
	c.mu.Lock()
	defer c.mu.Unlock()
	f := c.flux[canal]
	delete(c.flux, canal)
	return f
}
