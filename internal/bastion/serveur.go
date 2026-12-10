package bastion

import (
	"context"
	"errors"
	"log"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
)

const (
	// maxRebonds bounds the jumps open at the same time by a user.
	maxRebonds = 10
	// delaiPoignee bounds the handshake and the authentication.
	delaiPoignee = 30 * time.Second
	// intervalleVeille spaces the keepalives; veillesManquees without an
	// answer close the connection.
	intervalleVeille = 30 * time.Second
	veillesManquees  = 3
)

// Ceilings of the connections not yet authenticated (handshake in
// progress), per address (a /64 in IPv6) and in total; beyond them, the
// connection is closed at once. Replaced by the tests.
var (
	attentesParAdresse = 8
	attentesMax        = 64
)

// Serveur is the jump's SSH server.
type Serveur struct {
	d       *app.Deps
	cle     ssh.Signer
	config  *ssh.ServerConfig
	limite  limiteur
	attente attentes

	mu         sync.Mutex
	ecoute     net.Listener // current listener, nil before Servir and after the stop
	rebonds    map[*rebond]struct{}
	connexions map[*ssh.ServerConn]connexion
	arrete     bool           // no more jumps accepted
	enCours    sync.WaitGroup // reserved jumps, until their end is written
}

// connexion is an authenticated SSH connection: its account and its key.
type connexion struct {
	utilisateurID int64
	empreinte     string
}

// errSansEcoute: Rouvrir before Servir or after the stop.
var errSansEcoute = errors.New("bastion: rebond SSH arrêté")

var (
	_ app.Rebond          = (*Serveur)(nil)
	_ acces.Fermeur       = (*Serveur)(nil)
	_ acces.FermeurCle    = (*Serveur)(nil)
	_ acces.FermeurCompte = (*Serveur)(nil)
)

// NouveauServeur prepares the server: host key read from the database,
// drawn at first start.
func NouveauServeur(ctx context.Context, d *app.Deps) (*Serveur, error) {
	cle, err := chargerCleHote(ctx, d)
	if err != nil {
		return nil, err
	}
	s := &Serveur{d: d, cle: cle, rebonds: map[*rebond]struct{}{}, connexions: map[*ssh.ServerConn]connexion{}}
	s.config = &ssh.ServerConfig{
		PublicKeyCallback: s.authentifier,
		MaxAuthTries:      6,
		ServerVersion:     "SSH-2.0-Relais",
	}
	s.config.AddHostKey(cle)
	return s, nil
}

// CleHote returns the server's public host key.
func (s *Serveur) CleHote() ssh.PublicKey { return s.cle.PublicKey() }

// Servir accepts the connections of ln, then of the listener that
// replaces it (Rouvrir), until the end of ctx, which closes the listener
// and all the jumps; Servir then only returns once their end is written
// in the database.
func (s *Serveur) Servir(ctx context.Context, ln net.Listener) error {
	s.mu.Lock()
	s.ecoute = ln
	s.mu.Unlock()
	arret := make(chan struct{})
	go func() {
		defer close(arret)
		<-ctx.Done()
		s.mu.Lock()
		s.arrete = true
		courante := s.ecoute
		s.ecoute = nil
		s.mu.Unlock()
		if courante != nil {
			courante.Close()
		}
		s.fermer(func(*rebond) bool { return true }, raisonArret)
	}()
	for {
		nc, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				<-arret
				s.enCours.Wait()
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				s.mu.Lock()
				suivante := s.ecoute
				s.mu.Unlock()
				if suivante != nil && suivante != ln {
					ln = suivante
					continue
				}
				return nil
			}
			log.Printf("bastion: accept : %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go s.connexion(ctx, nc)
	}
}

// Ecoute returns the address of the current listener, empty if there is
// none (app.Rebond).
func (s *Serveur) Ecoute() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ecoute == nil {
		return ""
	}
	return s.ecoute.Addr().String()
}

// Rouvrir opens the listener on adresse, then closes the old one: Servir
// moves to the new one. On failure, the old one stays open. Established
// connections are not touched (app.Rebond).
func (s *Serveur) Rouvrir(adresse string) error {
	ln, err := net.Listen("tcp", adresse)
	if err != nil {
		return err
	}
	s.mu.Lock()
	ancienne := s.ecoute
	if s.arrete || ancienne == nil {
		s.mu.Unlock()
		ln.Close()
		return errSansEcoute
	}
	s.ecoute = ln
	s.mu.Unlock()
	ancienne.Close()
	log.Printf("bastion: rebond SSH sur %s", ln.Addr())
	return nil
}

// connexion runs an SSH connection: authentication, keepalive, channels.
func (s *Serveur) connexion(ctx context.Context, nc net.Conn) {
	cle := cleAdresse(nc.RemoteAddr())
	if s.limite.bloque(cle, time.Now()) || !s.attente.prendre(cle) {
		nc.Close()
		return
	}
	nc.SetDeadline(time.Now().Add(delaiPoignee))
	sc, canaux, requetes, err := ssh.NewServerConn(nc, s.config)
	s.attente.rendre(cle)
	if err != nil {
		nc.Close()
		return
	}
	nc.SetDeadline(time.Time{})
	arret := ctx
	ctx, annuler := context.WithCancel(ctx)
	defer annuler()
	go func() {
		<-ctx.Done()
		// At hub shutdown, the jumps are closed for this reason before the
		// connection's closing ends them as "fin".
		if arret.Err() != nil {
			s.fermer(func(r *rebond) bool { return r.sc == sc }, raisonArret)
		}
		sc.Close()
	}()
	// No global request is served: tcpip-forward is refused.
	go ssh.DiscardRequests(requetes)
	go s.veiller(ctx, sc)

	id, _ := strconv.ParseInt(sc.Permissions.Extensions[extUtilisateur], 10, 64)
	empreinte := sc.Permissions.Extensions[extEmpreinte]
	s.mu.Lock()
	s.connexions[sc] = connexion{utilisateurID: id, empreinte: empreinte}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.connexions, sc)
		s.mu.Unlock()
	}()
	for nch := range canaux {
		go s.canal(ctx, sc, id, empreinte, nch)
	}
}

// attentes counts the connections in handshake, per address and in
// total.
type attentes struct {
	mu         sync.Mutex
	total      int
	parAdresse map[string]int
}

// prendre reserves a slot for cle; false if a ceiling is reached.
func (a *attentes) prendre(cle string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.total >= attentesMax || a.parAdresse[cle] >= attentesParAdresse {
		return false
	}
	if a.parAdresse == nil {
		a.parAdresse = map[string]int{}
	}
	a.total++
	a.parAdresse[cle]++
	return true
}

// rendre frees cle's slot.
func (a *attentes) rendre(cle string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.total--
	if a.parAdresse[cle]--; a.parAdresse[cle] <= 0 {
		delete(a.parAdresse, cle)
	}
}

// veiller sends a keepalive per interval and closes the connection after
// veillesManquees intervals without an answer.
func (s *Serveur) veiller(ctx context.Context, sc *ssh.ServerConn) {
	var derniere atomic.Int64
	derniere.Store(time.Now().UnixNano())
	go func() {
		for {
			if _, _, err := sc.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				return
			}
			derniere.Store(time.Now().UnixNano())
			select {
			case <-ctx.Done():
				return
			case <-time.After(intervalleVeille):
			}
		}
	}()
	t := time.NewTicker(intervalleVeille)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if time.Since(time.Unix(0, derniere.Load())) > veillesManquees*intervalleVeille {
				s.fermer(func(r *rebond) bool { return r.sc == sc }, raisonInactivite)
				sc.Close()
				return
			}
		}
	}
}

// FermerUtilisateur closes the user's jumps to the boxes that garder
// refuses (acces.Fermeur).
func (s *Serveur) FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int {
	return s.fermer(func(r *rebond) bool { return r.utilisateurID == utilisateurID && !garder(r.boitierID) }, raisonAcces)
}

// FermerCle closes the jumps opened by the user with the key of the given
// fingerprint (SHA256:…), then the connections authenticated with it
// (acces.FermeurCle). Returns the number of jumps closed.
func (s *Serveur) FermerCle(utilisateurID int64, empreinte string) int {
	n := s.fermer(func(r *rebond) bool { return r.utilisateurID == utilisateurID && r.empreinte == empreinte }, raisonCle)
	s.fermerConnexions(func(c connexion) bool { return c.utilisateurID == utilisateurID && c.empreinte == empreinte })
	return n
}

// FermerCompte closes the jumps then the SSH connections of a disabled
// account (acces.FermeurCompte).
func (s *Serveur) FermerCompte(utilisateurID int64) {
	s.fermer(func(r *rebond) bool { return r.utilisateurID == utilisateurID }, raisonAcces)
	s.fermerConnexions(func(c connexion) bool { return c.utilisateurID == utilisateurID })
}

// fermerConnexions closes the SSH connections selected by choisir.
func (s *Serveur) fermerConnexions(choisir func(connexion) bool) {
	s.mu.Lock()
	var choisies []*ssh.ServerConn
	for sc, c := range s.connexions {
		if choisir(c) {
			choisies = append(choisies, sc)
		}
	}
	s.mu.Unlock()
	for _, sc := range choisies {
		sc.Close()
	}
}

// fermer closes the jumps selected by choisir and returns their number.
func (s *Serveur) fermer(choisir func(*rebond) bool, raison string) int {
	s.mu.Lock()
	var choisis []*rebond
	for r := range s.rebonds {
		if choisir(r) {
			choisis = append(choisis, r)
		}
	}
	s.mu.Unlock()
	n := 0
	for _, r := range choisis {
		if r.fermer(raison) {
			n++
		}
	}
	return n
}

// reserver registers r if its user has a slot left and the server is not
// stopped.
func (s *Serveur) reserver(r *rebond) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.arrete || s.nombreVerrou(r.utilisateurID) >= maxRebonds {
		return false
	}
	s.rebonds[r] = struct{}{}
	s.enCours.Add(1)
	return true
}

func (s *Serveur) liberer(r *rebond) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rebonds, r)
	s.enCours.Done()
}

// nombre returns the user's number of jumps.
func (s *Serveur) nombre(utilisateurID int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nombreVerrou(utilisateurID)
}

func (s *Serveur) nombreVerrou(utilisateurID int64) int {
	n := 0
	for r := range s.rebonds {
		if r.utilisateurID == utilisateurID {
			n++
		}
	}
	return n
}
