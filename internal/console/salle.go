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
)

// Cible désigne la console visée : boîtier et port, avec leurs noms affichés.
type Cible struct {
	BoitierID int64
	Boitier   string // nom du boîtier
	Port      string // ID du port, « console1 »
	NomPort   string // nom affiché, « Console 1 »
}

type cleSalle struct {
	boitier int64
	port    string
}

// Salles tient une salle par (boîtier, port) : un flux partagé par tous les
// navigateurs ouverts sur cette console.
type Salles struct {
	d      *app.Deps
	mu     sync.Mutex
	salles map[cleSalle]*salle
}

// NouvellesSalles rend un registre de salles vide.
func NouvellesSalles(d *app.Deps) *Salles {
	return &Salles{d: d, salles: map[cleSalle]*salle{}}
}

type salle struct {
	s     *Salles
	cle   cleSalle
	cible Cible

	pret chan struct{} // fermé une fois le flux ouvert ou refusé
	err  error         // refus d'ouverture, lu après pret

	flux agentproto.Flux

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
	sortie chan Envoi
	parti  bool // sous salle.mu : sortie fermée
}

// Sortie rend les envois destinés au navigateur ; elle est fermée quand le
// client quitte la salle ou que la salle se termine.
func (c *Client) Sortie() <-chan Envoi { return c.sortie }

// Rejoindre fait entrer u dans la salle de la cible, en ouvrant le flux sur
// le boîtier s'il est le premier ; cols et lignes servent à cette ouverture.
func (s *Salles) Rejoindre(c Cible, u *app.Utilisateur, cols, lignes int) (*Client, error) {
	k := cleSalle{c.BoitierID, c.Port}
	for {
		s.mu.Lock()
		sl, existe := s.salles[k]
		if !existe {
			sl = &salle{s: s, cle: k, cible: c, pret: make(chan struct{}), clients: map[*Client]struct{}{}}
			s.salles[k] = sl
		}
		s.mu.Unlock()
		if !existe {
			sl.ouvrir(u, cols, lignes)
		}
		<-sl.pret
		if sl.err != nil {
			return nil, sl.err
		}
		if cl, ok := sl.entrer(u); ok {
			return cl, nil
		}
		// Salle terminée entre-temps : en ouvrir une neuve.
	}
}

// retirer ôte la salle du registre si elle y est encore.
func (s *Salles) retirer(sl *salle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.salles[sl.cle] == sl {
		delete(s.salles, sl.cle)
	}
}

func (sl *salle) ouvrir(u *app.Utilisateur, cols, lignes int) {
	defer close(sl.pret)
	ctx, annuler := context.WithTimeout(context.Background(), delaiOuverture)
	defer annuler()
	f, err := sl.s.d.Agents.OuvrirFlux(ctx, sl.cible.BoitierID, agentproto.OuvrirFlux{
		Type: "console", Port: sl.cible.Port, Cols: cols, Lignes: lignes,
	})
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
	go sl.lire()
}

// entrer ajoute un client ; le premier arrivé a la main. Rend faux si la
// salle est déjà terminée.
func (sl *salle) entrer(u *app.Utilisateur) (*Client, bool) {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie {
		return nil, false
	}
	c := &Client{salle: sl, u: u, sortie: make(chan Envoi, fileClient)}
	sl.clients[c] = struct{}{}
	if len(sl.tampon) > 0 {
		c.envoyer(Envoi{Binaire: true, Donnees: append([]byte(nil), sl.tampon...)})
	}
	if sl.clavier == nil && len(sl.clients) == 1 {
		sl.donnerMain(c)
	}
	sl.diffuserEtat()
	sl.journaliser(u, "Ouvre la console "+sl.cible.NomPort)
	return c, true
}

// lire diffuse la sortie du flux jusqu'à sa fin.
func (sl *salle) lire() {
	b := make([]byte, 32<<10)
	for {
		n, err := sl.flux.Read(b)
		if n > 0 {
			sl.recevoir(b[:n])
		}
		if err != nil {
			raison := "Connexion au boîtier perdue"
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
				raison = err.Error()
			}
			sl.terminer(raison)
			return
		}
	}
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
	sl.enr.sortie(p)
	for c := range sl.clients {
		c.envoyer(Envoi{Binaire: true, Donnees: append([]byte(nil), p...)})
	}
	sl.purger()
}

// terminer clôt la salle : chaque navigateur reçoit {"t":"fin"}, le flux
// est fermé et l'enregistrement clos. Sans effet si déjà terminée.
func (sl *salle) terminer(raison string) {
	sl.mu.Lock()
	ok := sl.finir(raison)
	sl.mu.Unlock()
	if ok {
		sl.fermerFlux()
	}
}

// finir marque la salle terminée, prévient les navigateurs et clôt
// l'enregistrement ; sous salle.mu. Rend faux si elle l'était déjà.
func (sl *salle) finir(raison string) bool {
	if sl.finie {
		return false
	}
	sl.finie = true
	fin, _ := json.Marshal(map[string]string{"t": "fin", "raison": raison})
	for c := range sl.clients {
		c.envoyer(Envoi{Donnees: fin})
		c.fermer()
	}
	clear(sl.clients)
	sl.clavier = nil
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
			go sl.terminer("")
		}
	}
}

// donnerMain passe le clavier à c ; sous salle.mu.
func (sl *salle) donnerMain(c *Client) {
	sl.clavier = c
	sl.enr.marque("main: " + c.u.Nom)
}

// diffuserEtat envoie à chacun qui a la main et combien regardent ; sous salle.mu.
func (sl *salle) diffuserEtat() {
	nom, spectateurs := "", len(sl.clients)
	if sl.clavier != nil {
		nom = sl.clavier.u.Nom
		spectateurs--
	}
	for c := range sl.clients {
		b, _ := json.Marshal(struct {
			T           string `json:"t"`
			Clavier     string `json:"clavier"`
			Moi         bool   `json:"moi"`
			Spectateurs int    `json:"spectateurs"`
		}{"etat", nom, c == sl.clavier, spectateurs})
		c.envoyer(Envoi{Donnees: b})
	}
}

func (sl *salle) journaliser(u *app.Utilisateur, action string) {
	id := sl.cible.BoitierID
	if err := journal.Ecrire(context.Background(), sl.s.d.DB, &u.ID, u.Nom, &id, action, ""); err != nil {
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

// Taper envoie une frappe au boîtier, si c a la main.
func (c *Client) Taper(p []byte) {
	if f := c.auClavier(); f != nil {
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
	sl.journaliser(c.u, "Prend la main sur "+sl.cible.NomPort)
}

// Rendre libère le clavier si c l'a.
func (c *Client) Rendre() {
	sl := c.salle
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.finie || sl.clavier != c {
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
		dernier = sl.finir("")
	} else {
		sl.diffuserEtat()
	}
	sl.mu.Unlock()
	if dernier {
		sl.fermerFlux()
	}
}
