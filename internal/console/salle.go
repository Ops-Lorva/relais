package console

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

const (
	// tailleRattrapage is the recent output served to a newcomer.
	tailleRattrapage = 64 << 10
	// fileClient bounds a browser's pending sends; beyond it, it is
	// disconnected rather than slowing the room down.
	fileClient = 256
	// delaiOuverture bounds the opening of the stream on the box.
	delaiOuverture = 15 * time.Second
	// dureeRattrapage: the recent output of a closed console stays served at
	// the next opening for this long.
	dureeRattrapage = time.Hour
)

// Cible designates the targeted terminal: a port's console, with the
// displayed names, or the box's shell (Type "shell", without a port).
type Cible struct {
	BoitierID int64
	Boitier   string // box name
	Port      string // port ID, "console1"
	NomPort   string // displayed name, "Console 1"
	Type      string // "" or "console": serial console; "shell": box shell; "ssh": SSH address (Port = "ssh:<adresse>")
	// agentAncien: the agent predates agentproto.VersionAgentMin and does not
	// serve the shell; for an SSH address, agentproto.VersionAgentConnexions.
	agentAncien bool
	// ssh: address and authentication of an ssh target (ssh.go).
	ssh *paramSSH
}

// shell says whether the target is the box's shell.
func (c Cible) shell() bool { return c.Type == "shell" }

// prive says whether each opening has its own room, never shared: the
// box's shell, or an SSH session authenticated by whoever opens it.
func (c Cible) prive() bool { return c.shell() || c.ssh != nil }

// nom returns the terminal's displayed name: "Console 1" or "Shell".
func (c Cible) nom() string {
	if c.shell() {
		return "Shell"
	}
	return c.NomPort
}

// cleSalle designates a room; n, non-zero, distinguishes each shell.
type cleSalle struct {
	boitier int64
	port    string
	n       uint64
}

// Salles holds one room per (box, port): a stream shared by all the
// browsers open on that console. A shell or an SSH session is not shared:
// each opening has its own room.
type Salles struct {
	d       *app.Deps
	mu      sync.Mutex
	salles  map[cleSalle]*salle
	suivant uint64 // last shell number

	// derniers keeps the recent output of the consoles whose room has closed
	// (page reload, back on the tab), served to the next room; never that of
	// a shell or an SSH session.
	muDerniers sync.Mutex
	derniers   map[cleSalle]sortieGardee
}

// sortieGardee is the recent output of a closed console.
type sortieGardee struct {
	octets []byte
	quand  time.Time
}

// NouvellesSalles returns an empty room registry.
func NouvellesSalles(d *app.Deps) *Salles {
	return &Salles{d: d, salles: map[cleSalle]*salle{}, derniers: map[cleSalle]sortieGardee{}}
}

// garder retains the recent output of console k.
func (s *Salles) garder(k cleSalle, octets []byte) {
	if len(octets) == 0 {
		return
	}
	s.muDerniers.Lock()
	defer s.muDerniers.Unlock()
	s.derniers[k] = sortieGardee{append([]byte(nil), octets...), time.Now()}
}

// reprendre returns the kept output of console k, if it is recent.
func (s *Salles) reprendre(k cleSalle) []byte {
	s.muDerniers.Lock()
	defer s.muDerniers.Unlock()
	g, ok := s.derniers[k]
	if !ok || time.Since(g.quand) > dureeRattrapage {
		delete(s.derniers, k)
		return nil
	}
	return append([]byte(nil), g.octets...)
}

type salle struct {
	s     *Salles
	cle   cleSalle
	cible Cible

	pret chan struct{} // closed once the stream is opened or refused
	err  error         // opening refusal, read after pret

	flux agentproto.Flux
	// lecteur reads the host name from the prompt of a console or an SSH
	// session; nil for a shell. Called by lire alone, outside mu.
	lecteur *connexions.Lecteur
	// ouvreur opened the room; langue, theirs (log of an SSH session).
	ouvreur *app.Utilisateur
	langue  string

	mu      sync.Mutex
	clients map[*Client]struct{}
	clavier *Client
	tampon  []byte
	enr     *enregistrement
	finie   bool
}

// Envoi is a message for a browser: terminal output (binary) or JSON
// control message (text).
type Envoi struct {
	Binaire bool
	Donnees []byte
}

// Client is a browser present in a room.
type Client struct {
	salle  *salle
	u      *app.Utilisateur
	langue string // of the texts sent to the browser
	sortie chan Envoi
	parti  bool // under salle.mu: output closed
}

// Sortie returns the sends meant for the browser; it is closed when the
// client leaves the room or the room ends.
func (c *Client) Sortie() <-chan Envoi { return c.sortie }

// Rejoindre lets u into the target's room, opening the stream on the box
// if they are the first; cols and lignes serve for that opening. The texts
// sent to the browser are in the given language.
func (s *Salles) Rejoindre(c Cible, u *app.Utilisateur, langue string, cols, lignes int) (*Client, error) {
	k := cleSalle{boitier: c.BoitierID, port: c.Port}
	for {
		s.mu.Lock()
		if c.prive() {
			s.suivant++
			k.n = s.suivant
		}
		sl, existe := s.salles[k]
		if !existe {
			sl = &salle{s: s, cle: k, cible: c, pret: make(chan struct{}), clients: map[*Client]struct{}{}}
			if !c.prive() {
				sl.tampon = s.reprendre(k)
			}
			s.salles[k] = sl
		}
		s.mu.Unlock()
		if !existe {
			sl.ouvrir(u, langue, cols, lignes)
		}
		<-sl.pret
		if sl.err != nil {
			return nil, sl.err
		}
		if cl, ok := sl.entrer(u, langue); ok {
			return cl, nil
		}
		// Room ended in the meantime: open a fresh one.
	}
}

// MainLibre says whether u, joining the box's console port now, will have
// control: nobody but them in their room (Rejoindre gives it to the
// first). Their own tabs do not count: a reloaded page arrives before the
// old one has left the room, and control comes back to them on that
// departure.
func (s *Salles) MainLibre(boitierID int64, port string, u *app.Utilisateur) bool {
	s.mu.Lock()
	sl, existe := s.salles[cleSalle{boitier: boitierID, port: port}]
	s.mu.Unlock()
	if !existe {
		return true
	}
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie {
		return true
	}
	for c := range sl.clients {
		if c.u == nil || u == nil || c.u.ID != u.ID {
			return false
		}
	}
	return true
}

// retirer removes the room from the registry if it is still there.
func (s *Salles) retirer(sl *salle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.salles[sl.cle] == sl {
		delete(s.salles, sl.cle)
	}
}

func (sl *salle) ouvrir(u *app.Utilisateur, langue string, cols, lignes int) {
	defer close(sl.pret)
	sl.ouvreur, sl.langue = u, langue
	ctx, annuler := context.WithTimeout(context.Background(), delaiOuverture)
	defer annuler()
	var f agentproto.Flux
	var err error
	if sl.cible.ssh != nil {
		// Established in the background: the hub's prompts and the refusals go
		// through the terminal.
		f = ouvrirSSH(sl.s.d, sl.cible, u, langue, cols, lignes)
	} else {
		o := agentproto.OuvrirFlux{Type: "console", Port: sl.cible.Port, Cols: cols, Lignes: lignes}
		if sl.cible.shell() {
			o.Type, o.Port = "shell", ""
		}
		f, err = sl.s.d.Agents.OuvrirFlux(ctx, sl.cible.BoitierID, o)
	}
	if err == nil {
		sl.enr, err = nouvelEnregistrement(sl.s.d, sl.cible, u, cols, lignes)
		if err != nil {
			f.Close()
		}
	}
	if err != nil {
		sl.err = err
		sl.finie = true
		sl.s.retirer(sl)
		return
	}
	sl.flux = f
	switch {
	case sl.cible.ssh != nil:
		sl.lecteur = connexions.NouveauLecteur(sl.s.d, sl.cible.BoitierID, sl.cible.Port)
	case !sl.cible.shell():
		sl.lecteur = connexions.NouveauLecteur(sl.s.d, sl.cible.BoitierID, "console:"+sl.cible.Port)
	}
	go sl.lire()
}

// entrer adds a client; the first to arrive has control. Returns false if
// the room has already ended.
func (sl *salle) entrer(u *app.Utilisateur, langue string) (*Client, bool) {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie {
		return nil, false
	}
	c := &Client{salle: sl, u: u, langue: langue, sortie: make(chan Envoi, fileClient)}
	sl.clients[c] = struct{}{}
	if len(sl.tampon) > 0 {
		c.envoyer(Envoi{Binaire: true, Donnees: append([]byte(nil), sl.tampon...)})
	}
	if sl.clavier == nil && len(sl.clients) == 1 {
		sl.donnerMain(c)
	}
	sl.diffuserEtat()
	if sl.cible.ssh != nil {
		sl.journaliserDetail(u, "console.audit.ssh_opened", detailSSH(sl.cible, langue))
	} else if sl.cible.shell() {
		sl.journaliser(u, "console.audit.shell_opened")
	} else {
		sl.journaliser(u, "console.audit.opened")
	}
	return c, true
}

// lire broadcasts the stream's output until its end.
func (sl *salle) lire() {
	b := make([]byte, 32<<10)
	for {
		n, err := sl.flux.Read(b)
		if n > 0 {
			sl.recevoir(b[:n])
			if sl.lecteur != nil {
				sl.lecteur.Lire(b[:n])
			}
		}
		if err != nil {
			raison := motif{cle: "console.end.lost"}
			var fin *finSSH
			if errors.As(err, &fin) {
				raison = fin.m
			} else if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
				raison = motif{"console.end.error", []any{err.Error()}}
			} else if sl.cible.shell() && raisonFlux(sl.flux) == agentproto.RaisonFinFlux {
				raison = motif{cle: "console.end.shell_exited"}
			}
			sl.terminer(raison)
			return
		}
	}
}

// raisonFlux returns the stream's end reason, if the stream gives it
// (gateway stream): RaisonFinFlux for a shell exited on the box.
func raisonFlux(f agentproto.Flux) string {
	if r, ok := f.(interface{ Raison() string }); ok {
		return r.Raison()
	}
	return ""
}

func (sl *salle) recevoir(p []byte) {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie {
		return
	}
	sl.tampon = append(sl.tampon, p...)
	if len(sl.tampon) > tailleRattrapage {
		n := copy(sl.tampon, sl.tampon[len(sl.tampon)-tailleRattrapage:])
		sl.tampon = sl.tampon[:n]
	}
	if err := sl.enr.demarrer(); err != nil {
		// Session that cannot be recorded: it stops rather than going on without
		// a trace.
		if !sl.enr.signale {
			sl.enr.signale = true
			log.Printf("console: enregistrement de la session : %v", err)
			go sl.terminer(motif{"console.end.error", []any{err.Error()}})
		}
		return
	}
	sl.enr.sortie(p)
	for c := range sl.clients {
		c.envoyer(Envoi{Binaire: true, Donnees: append([]byte(nil), p...)})
	}
	sl.purger()
}

// motif is a room's end reason: a translation key and its parameters,
// translated for each browser; empty key = no reason.
type motif struct {
	cle  string
	args []any
}

// texte returns the reason in the given language.
func (m motif) texte(langue string) string {
	if m.cle == "" {
		return ""
	}
	return i18n.T(langue, m.cle, m.args...)
}

// terminer closes the room: each browser receives {"t":"fin"}, the stream
// is closed and the recording closed. No effect if already ended.
func (sl *salle) terminer(raison motif) {
	sl.mu.Lock()
	ok := sl.finir(raison)
	sl.mu.Unlock()
	if ok {
		sl.fermerFlux()
	}
}

// finir marks the room ended, notifies the browsers and closes the
// recording; under salle.mu. Returns false if it already was.
func (sl *salle) finir(raison motif) bool {
	if sl.finie {
		return false
	}
	sl.finie = true
	if !sl.cible.prive() {
		sl.s.garder(sl.cle, sl.tampon)
	}
	for c := range sl.clients {
		fin, _ := json.Marshal(map[string]string{"t": "fin", "raison": raison.texte(c.langue)})
		c.envoyer(Envoi{Donnees: fin})
		c.fermer()
	}
	clear(sl.clients)
	sl.clavier = nil
	if sl.cible.ssh != nil {
		detail := sl.cible.ssh.adresse.String()
		if t := raison.texte(sl.langue); t != "" {
			detail += " · " + t
		}
		sl.journaliserDetail(sl.ouvreur, "console.audit.ssh_closed", detail)
	}
	if err := sl.enr.clore(context.Background()); err != nil {
		log.Printf("console: enregistrement de la session %d : %v", sl.enr.id, err)
	}
	return true
}

// fermerFlux removes the room from the registry and closes the stream;
// outside salle.mu.
func (sl *salle) fermerFlux() {
	sl.s.retirer(sl)
	if err := sl.flux.Close(); err != nil {
		log.Printf("console: fermeture du flux : %v", err)
	}
}

// envoyer is called under salle.mu; a client that does not keep up is
// closed.
func (c *Client) envoyer(e Envoi) {
	if c.parti {
		return
	}
	select {
	case c.sortie <- e:
	default:
		c.fermer()
	}
}

func (c *Client) fermer() {
	if !c.parti {
		c.parti = true
		close(c.sortie)
	}
}

// purger removes the clients closed for overflow; under salle.mu.
func (sl *salle) purger() {
	change := false
	for c := range sl.clients {
		if c.parti {
			delete(sl.clients, c)
			if sl.clavier == c {
				sl.clavier = nil
			}
			change = true
		}
	}
	if change {
		sl.diffuserEtat()
		if len(sl.clients) == 0 {
			go sl.terminer(motif{})
		}
	}
}

// donnerMain passes the keyboard to c; under salle.mu.
func (sl *salle) donnerMain(c *Client) {
	sl.clavier = c
	sl.enr.marque("main: " + c.u.Nom)
}

// diffuserEtat sends each one who has control and how many are watching,
// with this text in their language (without text for a shell or an SSH
// session, which are not shared); under salle.mu.
func (sl *salle) diffuserEtat() {
	nom, spectateurs := "", len(sl.clients)
	if sl.clavier != nil {
		nom = sl.clavier.u.Nom
		spectateurs--
	}
	for c := range sl.clients {
		texte := i18n.T(c.langue, "console.state.free")
		if sl.cible.prive() {
			texte = ""
		} else if nom != "" {
			texte = i18n.T(c.langue, "console.state.keyboard", nom)
			if c == sl.clavier {
				texte = i18n.T(c.langue, "console.state.mine")
			}
			if spectateurs > 0 {
				texte += " · " + i18n.TN(c.langue, "console.state.viewers", spectateurs)
			}
		}
		b, _ := json.Marshal(struct {
			T           string `json:"t"`
			Clavier     string `json:"clavier"`
			Moi         bool   `json:"moi"`
			Spectateurs int    `json:"spectateurs"`
			Texte       string `json:"texte"`
		}{"etat", nom, c == sl.clavier, spectateurs, texte})
		c.envoyer(Envoi{Donnees: b})
	}
}

// journaliser writes the action (translation key) to the log, with the
// terminal's name as detail.
func (sl *salle) journaliser(u *app.Utilisateur, action string) {
	sl.journaliserDetail(u, action, sl.cible.nom())
}

func (sl *salle) journaliserDetail(u *app.Utilisateur, action, detail string) {
	id := sl.cible.BoitierID
	if err := journal.Ecrire(context.Background(), sl.s.d.DB, &u.ID, u.Nom, &id, action, detail); err != nil {
		log.Printf("console: journal : %v", err)
	}
}

// auClavier returns the stream if c has control and the room is active.
func (c *Client) auClavier() agentproto.Flux {
	sl := c.salle
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie || sl.clavier != c {
		return nil
	}
	return sl.flux
}

// Taper sends a keystroke to the box, if c has control; the first one
// starts the session's recording.
func (c *Client) Taper(p []byte) {
	if f := c.auClavier(); f != nil {
		if len(p) > 0 {
			sl := c.salle
			sl.mu.Lock()
			err := sl.enr.demarrer()
			signaler := err != nil && !sl.enr.signale
			sl.enr.signale = sl.enr.signale || err != nil
			sl.mu.Unlock()
			if err != nil {
				if signaler {
					log.Printf("console: enregistrement de la session : %v", err)
					sl.terminer(motif{"console.end.error", []any{err.Error()}})
				}
				return
			}
		}
		if _, err := f.Write(p); err != nil {
			log.Printf("console: frappe : %v", err)
		}
	}
}

// Taille resizes the box's terminal, if c has control.
func (c *Client) Taille(cols, lignes int) {
	if cols <= 0 || lignes <= 0 || cols > 1000 || lignes > 1000 {
		return
	}
	sl := c.salle
	sl.mu.Lock()
	if sl.finie || sl.clavier != c {
		sl.mu.Unlock()
		return
	}
	sl.enr.redimension(cols, lignes)
	f := sl.flux
	sl.mu.Unlock()
	if err := f.Taille(cols, lignes); err != nil {
		log.Printf("console: taille : %v", err)
	}
}

// Break sends a serial break, if c has control.
func (c *Client) Break() {
	if f := c.auClavier(); f != nil {
		if err := f.Break(); err != nil {
			log.Printf("console: break : %v", err)
		}
	}
}

// Main gives the keyboard to c.
func (c *Client) Main() {
	sl := c.salle
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie || c.parti || sl.clavier == c {
		return
	}
	sl.donnerMain(c)
	sl.diffuserEtat()
	sl.journaliser(c.u, "console.audit.took_control")
}

// Rendre releases the keyboard if c has it; no effect on a shell or an
// SSH session, which only have one client.
func (c *Client) Rendre() {
	sl := c.salle
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie || sl.clavier != c || sl.cible.prive() {
		return
	}
	sl.clavier = nil
	sl.diffuserEtat()
}

// Quitter makes c leave the room; the last one's departure closes the
// stream.
func (c *Client) Quitter() {
	sl := c.salle
	sl.mu.Lock()
	if _, present := sl.clients[c]; !present {
		sl.mu.Unlock()
		return
	}
	delete(sl.clients, c)
	c.fermer()
	if sl.clavier == c {
		sl.clavier = nil
	}
	dernier := len(sl.clients) == 0
	if dernier {
		dernier = sl.finir(motif{})
	} else {
		sl.diffuserEtat()
	}
	sl.mu.Unlock()
	if dernier {
		sl.fermerFlux()
	}
}
