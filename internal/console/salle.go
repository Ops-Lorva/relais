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
	// tailleRattrapage est la sortie récente servie à un nouvel arrivant.
	tailleRattrapage = 64 << 10
	// fileClient borne les envois en attente d'un navigateur ; au-delà, il
	// est déconnecté plutôt que de ralentir la salle.
	fileClient = 256
	// delaiOuverture borne l'ouverture du flux sur le boîtier.
	delaiOuverture = 15 * time.Second
	// dureeRattrapage : la sortie récente d'une console fermée reste servie
	// à la prochaine ouverture pendant ce délai.
	dureeRattrapage = time.Hour
)

// Cible désigne le terminal visé : la console d'un port, avec les noms
// affichés, ou le shell du boîtier (Type "shell", sans port).
type Cible struct {
	BoitierID int64
	Boitier   string // nom du boîtier
	Port      string // ID du port, « console1 »
	NomPort   string // nom affiché, « Console 1 »
	Type      string // "" ou "console" : console série ; "shell" : shell du boîtier ; "ssh" : adresse SSH (Port = « ssh:<adresse> »)
	// agentAncien : l'agent précède agentproto.VersionAgentMin et ne sert
	// pas le shell ; pour une adresse SSH, agentproto.VersionAgentConnexions.
	agentAncien bool
	// ssh : adresse et authentification d'une cible ssh (ssh.go).
	ssh *paramSSH
}

// shell dit si la cible est le shell du boîtier.
func (c Cible) shell() bool { return c.Type == "shell" }

// prive dit si chaque ouverture a sa salle, jamais partagée : shell du
// boîtier, ou session SSH authentifiée par celui qui l'ouvre.
func (c Cible) prive() bool { return c.shell() || c.ssh != nil }

// nom rend le nom affiché du terminal : « Console 1 » ou « Shell ».
func (c Cible) nom() string {
	if c.shell() {
		return "Shell"
	}
	return c.NomPort
}

// cleSalle désigne une salle ; n, non nul, distingue chaque shell.
type cleSalle struct {
	boitier int64
	port    string
	n       uint64
}

// Salles tient une salle par (boîtier, port) : un flux partagé par tous les
// navigateurs ouverts sur cette console. Un shell ou une session SSH n'est
// pas partagé : chaque ouverture a sa salle.
type Salles struct {
	d       *app.Deps
	mu      sync.Mutex
	salles  map[cleSalle]*salle
	suivant uint64 // dernier numéro de shell

	// derniers garde la sortie récente des consoles dont la salle s'est
	// fermée (rechargement de la page, retour sur l'onglet), servie à la
	// salle suivante ; jamais celle d'un shell ou d'une session SSH.
	muDerniers sync.Mutex
	derniers   map[cleSalle]sortieGardee
}

// sortieGardee est la sortie récente d'une console fermée.
type sortieGardee struct {
	octets []byte
	quand  time.Time
}

// NouvellesSalles rend un registre de salles vide.
func NouvellesSalles(d *app.Deps) *Salles {
	return &Salles{d: d, salles: map[cleSalle]*salle{}, derniers: map[cleSalle]sortieGardee{}}
}

// garder retient la sortie récente de la console k.
func (s *Salles) garder(k cleSalle, octets []byte) {
	if len(octets) == 0 {
		return
	}
	s.muDerniers.Lock()
	defer s.muDerniers.Unlock()
	s.derniers[k] = sortieGardee{append([]byte(nil), octets...), time.Now()}
}

// reprendre rend la sortie gardée de la console k, si elle est récente.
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

	pret chan struct{} // fermé une fois le flux ouvert ou refusé
	err  error         // refus d'ouverture, lu après pret

	flux agentproto.Flux
	// lecteur lit le nom d'hôte sur l'invite d'une console ou d'une
	// session SSH ; nil pour un shell. Appelé par lire seul, hors de mu.
	lecteur *connexions.Lecteur
	// ouvreur a ouvert la salle ; langue, la sienne (journal d'une
	// session SSH).
	ouvreur *app.Utilisateur
	langue  string

	mu      sync.Mutex
	clients map[*Client]struct{}
	clavier *Client
	tampon  []byte
	enr     *enregistrement
	finie   bool
}

// Envoi est un message pour un navigateur : sortie du terminal (binaire)
// ou message de contrôle JSON (texte).
type Envoi struct {
	Binaire bool
	Donnees []byte
}

// Client est un navigateur présent dans une salle.
type Client struct {
	salle  *salle
	u      *app.Utilisateur
	langue string // des textes envoyés au navigateur
	sortie chan Envoi
	parti  bool // sous salle.mu : sortie fermée
}

// Sortie rend les envois destinés au navigateur ; elle est fermée quand le
// client quitte la salle ou que la salle se termine.
func (c *Client) Sortie() <-chan Envoi { return c.sortie }

// Rejoindre fait entrer u dans la salle de la cible, en ouvrant le flux sur
// le boîtier s'il est le premier ; cols et lignes servent à cette ouverture.
// Les textes envoyés au navigateur sont dans la langue donnée.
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
		// Salle terminée entre-temps : en ouvrir une neuve.
	}
}

// MainLibre dit si u, rejoignant maintenant la console port du boîtier, y
// aura la main : personne d'autre que lui dans sa salle (Rejoindre la
// donne au premier). Ses propres onglets n'y comptent pas : une page
// rechargée arrive avant que l'ancienne ait quitté la salle, et la main
// lui revient à ce départ.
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

// retirer ôte la salle du registre si elle y est encore.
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
		// Établie en arrière-plan : les invites du hub et les refus passent
		// par le terminal.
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

// entrer ajoute un client ; le premier arrivé a la main. Rend faux si la
// salle est déjà terminée.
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

// lire diffuse la sortie du flux jusqu'à sa fin.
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

// raisonFlux rend la raison de fin du flux, si le flux la donne (flux de
// la passerelle) : RaisonFinFlux pour un shell quitté sur le boîtier.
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
		// Session non enregistrable : elle s'arrête plutôt que de
		// continuer sans trace.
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

// motif est la raison de fin d'une salle : une clé de traduction et ses
// paramètres, traduite pour chaque navigateur ; clé vide = sans raison.
type motif struct {
	cle  string
	args []any
}

// texte rend le motif dans la langue donnée.
func (m motif) texte(langue string) string {
	if m.cle == "" {
		return ""
	}
	return i18n.T(langue, m.cle, m.args...)
}

// terminer clôt la salle : chaque navigateur reçoit {"t":"fin"}, le flux
// est fermé et l'enregistrement clos. Sans effet si déjà terminée.
func (sl *salle) terminer(raison motif) {
	sl.mu.Lock()
	ok := sl.finir(raison)
	sl.mu.Unlock()
	if ok {
		sl.fermerFlux()
	}
}

// finir marque la salle terminée, prévient les navigateurs et clôt
// l'enregistrement ; sous salle.mu. Rend faux si elle l'était déjà.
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

// fermerFlux retire la salle du registre et ferme le flux ; hors salle.mu.
func (sl *salle) fermerFlux() {
	sl.s.retirer(sl)
	if err := sl.flux.Close(); err != nil {
		log.Printf("console: fermeture du flux : %v", err)
	}
}

// envoyer est appelé sous salle.mu ; un client qui ne suit pas est fermé.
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

// purger retire les clients fermés pour débordement ; sous salle.mu.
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

// donnerMain passe le clavier à c ; sous salle.mu.
func (sl *salle) donnerMain(c *Client) {
	sl.clavier = c
	sl.enr.marque("main: " + c.u.Nom)
}

// diffuserEtat envoie à chacun qui a la main et combien regardent, avec ce
// texte dans sa langue (sans texte pour un shell ou une session SSH, qui
// ne sont pas partagés) ; sous salle.mu.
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

// journaliser écrit l'action (clé de traduction) au journal, avec le nom
// du terminal pour détail.
func (sl *salle) journaliser(u *app.Utilisateur, action string) {
	sl.journaliserDetail(u, action, sl.cible.nom())
}

func (sl *salle) journaliserDetail(u *app.Utilisateur, action, detail string) {
	id := sl.cible.BoitierID
	if err := journal.Ecrire(context.Background(), sl.s.d.DB, &u.ID, u.Nom, &id, action, detail); err != nil {
		log.Printf("console: journal : %v", err)
	}
}

// auClavier rend le flux si c a la main et la salle est active.
func (c *Client) auClavier() agentproto.Flux {
	sl := c.salle
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie || sl.clavier != c {
		return nil
	}
	return sl.flux
}

// Taper envoie une frappe au boîtier, si c a la main ; la première
// démarre l'enregistrement de la session.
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

// Taille redimensionne le terminal du boîtier, si c a la main.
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

// Break envoie un break série, si c a la main.
func (c *Client) Break() {
	if f := c.auClavier(); f != nil {
		if err := f.Break(); err != nil {
			log.Printf("console: break : %v", err)
		}
	}
}

// Main donne le clavier à c.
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

// Rendre libère le clavier si c l'a ; sans effet sur un shell ou une
// session SSH, qui n'ont qu'un client.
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

// Quitter fait sortir c de la salle ; le départ du dernier ferme le flux.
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
