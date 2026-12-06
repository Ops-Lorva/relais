package bastion

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// delaiOuverture borne l'ouverture du flux tcp sur le boîtier.
const delaiOuverture = 15 * time.Second

// Raisons de fin d'un rebond (rebonds_ssh.raison_fin).
const (
	raisonFin        = "fin"        // fermé par le poste
	raisonBoitier    = "boitier"    // fermé par le boîtier ou le lien agent
	raisonAcces      = "acces"      // accès au boîtier perdu
	raisonCle        = "cle"        // clé retirée
	raisonInactivite = "inactivite" // keepalive sans réponse
	raisonArret      = "arret"      // arrêt du hub
)

// directTCPIP est la charge d'ouverture d'un canal direct-tcpip (RFC 4254 § 7.2).
type directTCPIP struct {
	Hote        string
	Port        uint32
	Origine     string
	PortOrigine uint32
}

// apresVerification est appelé entre la vérification des droits et la
// réservation du rebond ; remplacé par les tests pour y glisser un
// retrait.
var apresVerification = func() {}

// rebond est un canal direct-tcpip relayé dans un flux tcp.
type rebond struct {
	utilisateurID int64
	boitierID     int64
	empreinte     string
	sc            *ssh.ServerConn

	mu     sync.Mutex
	raison string // première raison de fin, vide tant qu'il est ouvert
	ch     ssh.Channel
	flux   agentproto.Flux
}

// brancher pose le canal et le flux ; faux si le rebond a été fermé
// pendant l'ouverture.
func (r *rebond) brancher(ch ssh.Channel, f agentproto.Flux) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.raison != "" {
		return false
	}
	r.ch, r.flux = ch, f
	return true
}

// fermer ferme le rebond ; faux s'il l'était déjà.
func (r *rebond) fermer(raison string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.raison != "" {
		return false
	}
	r.raison = raison
	if r.ch != nil {
		r.ch.Close()
	}
	if r.flux != nil {
		r.flux.Close()
	}
	return true
}

func (r *rebond) raisonFin() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.raison
}

// refus rejette un canal avec un texte dans la langue de l'utilisateur.
func refus(nch ssh.NewChannel, motif ssh.RejectionReason, langue, cle string) {
	nch.Reject(motif, i18n.T(langue, cle))
}

// canal sert une demande d'ouverture de canal : seul direct-tcpip vers le
// port 22 d'un boîtier visible et en ligne est accepté. Compte, clé et
// droits sont relus ici, pas à la connexion.
func (s *Serveur) canal(ctx context.Context, sc *ssh.ServerConn, utilisateurID int64, empreinte string, nch ssh.NewChannel) {
	u, langue, err := s.utilisateur(ctx, utilisateurID)
	if err != nil {
		log.Printf("bastion: utilisateur %d : %v", utilisateurID, err)
		nch.Reject(ssh.ConnectionFailed, "")
		return
	}
	if u == nil {
		refus(nch, ssh.Prohibited, "fr", "bastion.refus.compte")
		return
	}
	if nch.ChannelType() != "direct-tcpip" {
		refus(nch, ssh.UnknownChannelType, langue, "bastion.refus.type")
		return
	}
	if ok, err := s.cleActive(ctx, u.ID, empreinte); err != nil || !ok {
		refus(nch, ssh.Prohibited, langue, "bastion.refus.compte")
		return
	}
	var dt directTCPIP
	if err := ssh.Unmarshal(nch.ExtraData(), &dt); err != nil || dt.Port != 22 {
		refus(nch, ssh.Prohibited, langue, "bastion.refus.cible")
		return
	}
	var (
		boitierID int64
		nom       string
		site      *int64
		version   string
	)
	err = s.d.DB.QueryRowContext(ctx, `SELECT id, nom, site_id, IFNULL(version_agent, '') FROM boitiers WHERE revoque_le IS NULL
		AND (lower(nom) = lower(?) OR ip_tunnel = ?)`, dt.Hote, dt.Hote).Scan(&boitierID, &nom, &site, &version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("bastion: boîtier %q : %v", dt.Hote, err)
	}
	if err != nil || !auth.PeutVoirSite(u, site) || !u.Peut(droits.ConsoleOuvrir) {
		refus(nch, ssh.Prohibited, langue, "bastion.refus.cible")
		return
	}
	if !s.d.Agents.EnLigne(boitierID) {
		refus(nch, ssh.ConnectionFailed, langue, "bastion.refus.hors_ligne")
		return
	}
	// Un agent trop ancien ignore la demande de flux tcp : refusé ici,
	// avec ce motif plutôt qu'un sshd injoignable.
	if agentproto.AgentTropAncien(version) {
		refus(nch, ssh.ConnectionFailed, langue, "bastion.refus.agent_ancien")
		return
	}

	apresVerification()
	r := &rebond{utilisateurID: u.ID, boitierID: boitierID, empreinte: empreinte, sc: sc}
	if !s.reserver(r) {
		refus(nch, ssh.ResourceShortage, langue, "bastion.refus.trop")
		return
	}
	defer s.liberer(r)
	// Un retrait écrit avant la réservation a pu chercher le rebond sans le
	// trouver : droits et clé sont relus maintenant qu'il est inscrit. Un
	// retrait écrit après le trouvera.
	if ok, err := s.toujoursPermis(ctx, u.ID, empreinte, boitierID); err != nil || !ok {
		refus(nch, ssh.Prohibited, langue, "bastion.refus.cible")
		return
	}
	octx, annuler := context.WithTimeout(ctx, delaiOuverture)
	f, err := s.d.Agents.OuvrirFlux(octx, boitierID, agentproto.OuvrirFlux{Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH})
	annuler()
	if err != nil {
		log.Printf("bastion: flux tcp vers %s : %v", nom, err)
		refus(nch, ssh.ConnectionFailed, langue, "bastion.refus.ouverture")
		return
	}
	ch, requetes, err := nch.Accept()
	if err != nil {
		f.Close()
		return
	}
	go ssh.DiscardRequests(requetes)
	if !r.brancher(ch, f) {
		ch.Close()
		f.Close()
		return
	}

	adresse := hote(sc.RemoteAddr())
	debut := time.Now()
	res, err := s.d.DB.Exec(`INSERT INTO rebonds_ssh (utilisateur_id, boitier_id, empreinte, adresse, debut) VALUES (?, ?, ?, ?, ?)`,
		u.ID, boitierID, empreinte, adresse, debut.Unix())
	if err != nil {
		log.Printf("bastion: rebond vers %s : %v", nom, err)
		r.fermer(raisonArret)
		return
	}
	ligne, _ := res.LastInsertId()
	if err := journal.Ecrire(context.Background(), s.d.DB, &u.ID, u.Nom, &boitierID, "journal.ssh_jump", adresse); err != nil {
		log.Printf("bastion: journal : %v", err)
	}
	s.d.Evenements.Publier(evenements.Evenement{Type: evenements.TerminalOuvert, Quand: debut, BoitierID: &boitierID,
		ActeurID: &u.ID, Acteur: u.Nom, Detail: map[string]string{"type": "ssh"}})

	entree, sortie := relayer(r, ch, f)

	raison := r.raisonFin()
	if _, err := s.d.DB.Exec(`UPDATE rebonds_ssh SET fin = ?, octets_entree = ?, octets_sortie = ?, raison_fin = ? WHERE id = ?`,
		time.Now().Unix(), entree, sortie, raison, ligne); err != nil {
		log.Printf("bastion: fin du rebond %d : %v", ligne, err)
	}
	if err := journal.Ecrire(context.Background(), s.d.DB, &u.ID, u.Nom, &boitierID, "journal.ssh_jump_end",
		fmt.Sprintf("%s · ↑ %d · ↓ %d", raison, entree, sortie)); err != nil {
		log.Printf("bastion: journal : %v", err)
	}
}

// toujoursPermis relit le compte, la clé et le droit sur le site du
// boîtier.
func (s *Serveur) toujoursPermis(ctx context.Context, utilisateurID int64, empreinte string, boitierID int64) (bool, error) {
	u, _, err := s.utilisateur(ctx, utilisateurID)
	if err != nil || u == nil {
		return false, err
	}
	if ok, err := s.cleActive(ctx, utilisateurID, empreinte); err != nil || !ok {
		return false, err
	}
	var site *int64
	err = s.d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&site)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return auth.PeutVoirSite(u, site) && u.Peut(droits.ConsoleOuvrir), nil
}

// relayer copie les octets dans les deux sens jusqu'à la fin de l'un
// d'eux, qui ferme tout le rebond (pas de demi-fermeture), et rend les
// volumes : entree du poste vers le boîtier, sortie du boîtier vers le
// poste.
func relayer(r *rebond, ch ssh.Channel, f agentproto.Flux) (entree, sortie int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		entree, _ = io.Copy(f, ch)
		r.fermer(raisonFin)
	}()
	go func() {
		defer wg.Done()
		sortie, _ = io.Copy(ch, f)
		r.fermer(raisonBoitier)
	}()
	wg.Wait()
	return entree, sortie
}
