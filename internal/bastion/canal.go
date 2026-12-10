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

// delaiOuverture bounds the opening of the tcp stream on the box.
const delaiOuverture = 15 * time.Second

// End reasons of a jump (rebonds_ssh.raison_fin).
const (
	raisonFin        = "fin"        // closed by the workstation
	raisonBoitier    = "boitier"    // closed by the box or the agent link
	raisonAcces      = "acces"      // access to the box lost
	raisonCle        = "cle"        // key removed
	raisonInactivite = "inactivite" // keepalive without an answer
	raisonArret      = "arret"      // hub shutdown
)

// directTCPIP is the opening payload of a direct-tcpip channel (RFC 4254 § 7.2).
type directTCPIP struct {
	Hote        string
	Port        uint32
	Origine     string
	PortOrigine uint32
}

// apresVerification is called between the rights check and the
// reservation of the jump; replaced by the tests to slip a removal in.
var apresVerification = func() {}

// rebond is a direct-tcpip channel relayed in a tcp stream.
type rebond struct {
	utilisateurID int64
	boitierID     int64
	empreinte     string
	sc            *ssh.ServerConn

	mu     sync.Mutex
	raison string // first end reason, empty while it is open
	ch     ssh.Channel
	flux   agentproto.Flux
}

// brancher sets the channel and the stream; false if the jump was closed
// during the opening.
func (r *rebond) brancher(ch ssh.Channel, f agentproto.Flux) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.raison != "" {
		return false
	}
	r.ch, r.flux = ch, f
	return true
}

// fermer closes the jump; false if it already was.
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

// refus rejects a channel with a text in the user's language.
func refus(nch ssh.NewChannel, motif ssh.RejectionReason, langue, cle string) {
	nch.Reject(motif, i18n.T(langue, cle))
}

// canal serves a channel opening request: only direct-tcpip to port 22
// of a visible and online box is accepted. Account, key and rights are
// reread here, not at connection.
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
	// A lite box would relay to its host's own sshd: refused here.
	if s.d.Agents.Lite(boitierID) {
		refus(nch, ssh.Prohibited, langue, "bastion.refus.lite")
		return
	}
	// An agent that is too old ignores the tcp stream request: refused here,
	// with this reason rather than an unreachable sshd.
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
	// A removal written before the reservation may have looked for the jump
	// without finding it: rights and key are reread now that it is
	// registered. A removal written afterwards will find it.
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

// toujoursPermis rereads the account, the key and the right on the box's
// site.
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

// relayer copies the bytes in both directions until one of them ends,
// which closes the whole jump (no half-close), and returns the volumes:
// entree from the workstation to the box, sortie from the box to the
// workstation.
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
