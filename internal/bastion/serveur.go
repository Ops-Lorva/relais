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
	// maxRebonds borne les rebonds ouverts en même temps par un utilisateur.
	maxRebonds = 10
	// delaiPoignee borne la poignée de main et l'authentification.
	delaiPoignee = 30 * time.Second
	// intervalleVeille espace les keepalive ; veillesManquees sans réponse
	// ferment la connexion.
	intervalleVeille = 30 * time.Second
	veillesManquees  = 3
)

// Plafonds des connexions pas encore authentifiées (poignée de main en
// cours), par adresse (un /64 en IPv6) et en tout ; au-delà, la connexion
// est fermée aussitôt. Remplacés par les tests.
var (
	attentesParAdresse = 8
	attentesMax        = 64
)

// Serveur est le serveur SSH du rebond.
type Serveur struct {
	d       *app.Deps
	cle     ssh.Signer
	config  *ssh.ServerConfig
	limite  limiteur
	attente attentes

	mu         sync.Mutex
	ecoute     net.Listener // écoute en cours, nil avant Servir et après l'arrêt
	rebonds    map[*rebond]struct{}
	connexions map[*ssh.ServerConn]connexion
	arrete     bool           // plus aucun rebond accepté
	enCours    sync.WaitGroup // rebonds réservés, jusqu'à leur fin écrite
}

// connexion est une connexion SSH authentifiée : son compte et sa clé.
type connexion struct {
	utilisateurID int64
	empreinte     string
}

// errSansEcoute : Rouvrir avant Servir ou après l'arrêt.
var errSansEcoute = errors.New("bastion: rebond SSH arrêté")

var (
	_ app.Rebond          = (*Serveur)(nil)
	_ acces.Fermeur       = (*Serveur)(nil)
	_ acces.FermeurCle    = (*Serveur)(nil)
	_ acces.FermeurCompte = (*Serveur)(nil)
)

// NouveauServeur prépare le serveur : clé d'hôte lue en base, tirée au
// premier démarrage.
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

// CleHote rend la clé publique d'hôte du serveur.
func (s *Serveur) CleHote() ssh.PublicKey { return s.cle.PublicKey() }

// Servir accepte les connexions de ln, puis de l'écoute qui la remplace
// (Rouvrir), jusqu'à la fin de ctx, qui ferme l'écoute et tous les
// rebonds ; Servir ne rend alors la main qu'une fois leur fin écrite en
// base.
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

// Ecoute rend l'adresse de l'écoute en cours, vide s'il n'y en a pas
// (app.Rebond).
func (s *Serveur) Ecoute() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ecoute == nil {
		return ""
	}
	return s.ecoute.Addr().String()
}

// Rouvrir ouvre l'écoute sur adresse, puis ferme l'ancienne : Servir
// passe à la nouvelle. En cas d'échec, l'ancienne reste ouverte. Les
// connexions établies ne sont pas touchées (app.Rebond).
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

// connexion mène une connexion SSH : authentification, keepalive, canaux.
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
		// À l'arrêt du hub, les rebonds sont clos pour cette raison avant
		// que la fermeture de la connexion ne les termine en « fin ».
		if arret.Err() != nil {
			s.fermer(func(r *rebond) bool { return r.sc == sc }, raisonArret)
		}
		sc.Close()
	}()
	// Aucune requête globale n'est servie : tcpip-forward est refusé.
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

// attentes compte les connexions en poignée de main, par adresse et en
// tout.
type attentes struct {
	mu         sync.Mutex
	total      int
	parAdresse map[string]int
}

// prendre réserve une place pour cle ; faux si un plafond est atteint.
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

// rendre libère la place de cle.
func (a *attentes) rendre(cle string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.total--
	if a.parAdresse[cle]--; a.parAdresse[cle] <= 0 {
		delete(a.parAdresse, cle)
	}
}

// veiller envoie un keepalive par intervalle et ferme la connexion après
// veillesManquees intervalles sans réponse.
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

// FermerUtilisateur ferme les rebonds de l'utilisateur vers les boîtiers
// que garder refuse (acces.Fermeur).
func (s *Serveur) FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int {
	return s.fermer(func(r *rebond) bool { return r.utilisateurID == utilisateurID && !garder(r.boitierID) }, raisonAcces)
}

// FermerCle ferme les rebonds ouverts par l'utilisateur avec la clé
// d'empreinte donnée (SHA256:…), puis les connexions authentifiées avec
// elle (acces.FermeurCle). Rend le nombre de rebonds fermés.
func (s *Serveur) FermerCle(utilisateurID int64, empreinte string) int {
	n := s.fermer(func(r *rebond) bool { return r.utilisateurID == utilisateurID && r.empreinte == empreinte }, raisonCle)
	s.fermerConnexions(func(c connexion) bool { return c.utilisateurID == utilisateurID && c.empreinte == empreinte })
	return n
}

// FermerCompte ferme les rebonds puis les connexions SSH d'un compte
// désactivé (acces.FermeurCompte).
func (s *Serveur) FermerCompte(utilisateurID int64) {
	s.fermer(func(r *rebond) bool { return r.utilisateurID == utilisateurID }, raisonAcces)
	s.fermerConnexions(func(c connexion) bool { return c.utilisateurID == utilisateurID })
}

// fermerConnexions ferme les connexions SSH retenues par choisir.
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

// fermer ferme les rebonds retenus par choisir et rend leur nombre.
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

// reserver inscrit r s'il reste une place à son utilisateur et que le
// serveur n'est pas arrêté.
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

// nombre rend le nombre de rebonds de l'utilisateur.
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
