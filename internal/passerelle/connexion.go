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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// catalogues translate the actions written to the log by the gateway.
//
//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// connexion is the WebSocket link of an authenticated box.
type connexion struct {
	p         *Passerelle
	ws        *websocket.Conn
	boitierID int64
	nom       string
	adresse   netip.Addr // source IP of the connection
	client    string     // client address, behind RELAIS_TRUSTED_PROXIES (journal)
	viaTunnel bool       // arrived through the tunnel, not through the public URL
	// recordedLite: boitiers.mode is lite. lite and capabilities are set
	// from bonjour, before the connection is registered, then only read.
	recordedLite bool
	lite         bool
	capabilities []string

	// retiree is set by Passerelle.Fermer, under p.mu.
	retiree bool

	ctx     context.Context
	annuler context.CancelFunc

	// vu is only read and written by the read loop.
	vu time.Time

	// messages carries, in arrival order, the messages meant for the
	// SurMessage hooks to a single consumer: an execution's output goes
	// before its end. sature (read loop only) is set when the queue has
	// overflowed.
	messages chan messageRecu
	sature   bool

	mu            sync.Mutex
	ferme         bool
	flux          map[uint32]*flux
	prochainCanal uint32
}

// servirAgent authenticates the box by its token, before any opening of
// the WebSocket, then holds the connection until its end.
func (p *Passerelle) servirAgent(w http.ResponseWriter, r *http.Request) {
	client := app.AdresseClient(r, p.d.Cfg.ProxiesFiables)
	jeton, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || jeton == "" || len(jeton) > 256 {
		refuserJeton(w)
		return
	}
	var id int64
	var nom, ip, cible, mode string
	var revoque bool
	err := p.d.DB.QueryRowContext(r.Context(),
		`SELECT id, nom, IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, ''), revoque_le IS NOT NULL, mode FROM boitiers WHERE jeton_hash = ?`,
		store.HashJeton(jeton)).Scan(&id, &nom, &ip, &cible, &revoque, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		p.journaliserRefus(r.Context(), nil, "", client)
		refuserJeton(w)
		return
	}
	if err != nil {
		log.Printf("passerelle: authentification d'un boîtier : %v", err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return
	}
	if revoque {
		p.journaliserRefus(r.Context(), &id, nom, client)
		agentproto.RefuserRevoque(w)
		return
	}
	// Through the tunnel, RemoteAddr is the peer's tunnel address: it must be
	// that of the token's box.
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
		return // Accept has already answered
	}
	ws.SetReadLimit(tailleMaxMessage)
	ctx, annuler := context.WithCancel(r.Context())
	c := &connexion{
		p: p, ws: ws, boitierID: id, nom: nom, adresse: adresse, client: client, viaTunnel: tunnel.ViaTunnel(r.Context()),
		ctx: ctx, annuler: annuler,
		flux:         map[uint32]*flux{},
		messages:     make(chan messageRecu, fileMessagesMax),
		recordedLite: mode == agentproto.ModeLite,
	}
	defer c.fin()
	c.executer()
}

// journaliserRefus writes a token refused, unknown (boitierID nil) or
// of a revoked box, with the client's address; bounded per address
// (journal.EcrireEchec).
func (p *Passerelle) journaliserRefus(ctx context.Context, boitierID *int64, nom, client string) {
	if _, err := journal.EcrireEchec(ctx, p.d.DB, nil, nom, boitierID, "gateway.audit.token_refused", client, app.CleLimite(client)); err != nil {
		log.Printf("passerelle: journal : %v", err)
	}
}

func refuserJeton(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "jeton refusé", http.StatusUnauthorized)
}

// executer waits for bonjour, registers the connection, then reads until
// the end.
func (c *connexion) executer() {
	p := c.p
	bonjour, ok := c.attendreBonjour()
	if !ok {
		return
	}
	c.vu = p.maintenant()
	// A box recorded lite stays lite whatever its bonjour says.
	c.lite = c.recordedLite || bonjour.Mode == agentproto.ModeLite
	if c.lite {
		c.capabilities = bonjour.Capabilities
	}
	// Read before the hello overwrites it: how long the box was away
	// (boitier.en_ligne tells a return, not every connection).
	var vuAvant int64
	p.d.DB.QueryRowContext(c.ctx, `SELECT IFNULL(vu_le, 0) FROM boitiers WHERE id = ?`, c.boitierID).Scan(&vuAvant)
	if err := p.majBonjour(c.ctx, c.boitierID, bonjour, c.vu.Unix()); err != nil {
		log.Printf("passerelle: bonjour de %s : %v", c.nom, err)
		c.ws.Close(websocket.StatusInternalError, "erreur interne")
		return
	}
	p.signalerEtat(c.boitierID, bonjour.Etat)

	ancienne, crochets := p.inscrire(c)
	if ancienne != nil {
		go ancienne.ws.Close(websocket.StatusNormalClosure, "connexion remplacée")
		// Two agents with the same token take turns: bounded per box.
		if _, err := journal.EcrireEchec(c.ctx, p.d.DB, nil, c.nom, &c.boitierID, "gateway.audit.connection_replaced",
			ancienne.client+" → "+c.client, "boitier:"+strconv.FormatInt(c.boitierID, 10)); err != nil {
			log.Printf("passerelle: journal : %v", err)
		}
	}
	m, _ := agentproto.Nouveau(agentproto.TBienvenue, agentproto.Bienvenue{
		BoitierID: c.boitierID, Nom: c.nom, Heure: p.maintenant().Unix(),
	})
	if err := c.envoyer(m); err != nil {
		return
	}
	if err := journal.Ecrire(c.ctx, p.d.DB, nil, c.nom, &c.boitierID, "gateway.audit.connected", bonjour.VersionAgent+" · "+c.client); err != nil {
		log.Printf("passerelle: journal : %v", err)
	}
	absent := int64(0)
	if vuAvant > 0 {
		absent = max(c.vu.Unix()-vuAvant, 0)
	}
	p.d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierEnLigne, Quand: p.maintenant(), BoitierID: &c.boitierID,
		Detail: map[string]string{"nom": c.nom, "absent": strconv.FormatInt(absent, 10)}})
	// Outside the read loop: a hook can open a stream, whose response must be
	// read.
	go func() {
		for _, f := range crochets {
			f(c.boitierID)
		}
	}()

	go c.pinger()
	go c.traiterMessages()
	c.lire()
	// The consumer finishes the queue then stops.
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

// lire handles the box's messages. A silence longer than delaiInactivite
// closes the connection.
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
		// Also to the hooks: some errors are shown on the sheet.
		c.confier(m)
	default:
		// The other types go to the SurMessage hooks, outside the read loop;
		// without a hook, they are ignored: a more recent agent stays accepted.
		c.confier(m)
	}
}

// messageRecu is a message waiting for its hooks.
type messageRecu struct {
	m        agentproto.Message
	crochets []func(int64, agentproto.Message)
}

// confier puts m into the hooks' queue, without waiting: a full queue
// cuts the connection, the box reconnects and resynchronises.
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

// traiterMessages calls the SurMessage hooks in arrival order, until the
// queue is closed at the end of the read.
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

// toucher updates vu_le, at most every intervalleVu.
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

// fin closes the streams and removes the connection, if it has not been
// replaced.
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
	// c.ctx is cancelled: the final writes go through a fresh context.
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
	if c.refuses(m) {
		return agentproto.ErrLiteRefused
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.ecrireTexte(b)
}

// ecrireTexte and ecrireTrame bound each write to delaiEcriture: a box
// that no longer reads is disconnected, it does not block the hub.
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
