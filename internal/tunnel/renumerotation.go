package tunnel

// Renumbering: during the switchover, the hub carries the .1 address of
// both networks and each peer accepts its old and its new IP. Each box,
// online or at its next connection, receives its new configuration; the
// connection that arrives from its new IP validates its switchover. When
// no box is waiting any more, the old network is removed.

import (
	"context"
	"errors"
	"log"
	"net/netip"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// ErrRenumerotationEnCours refuses a network change during a renumbering.
var ErrRenumerotationEnCours = errors.New("tunnel: renumérotation en cours")

// EtatRenumerotation describes the renumbering in progress.
type EtatRenumerotation struct {
	EnCours         bool
	Ancien, Nouveau netip.Prefix
	Faits, Total    int
	Attente         []string // names of the boxes that have not switched over
}

// ChangerReseau moves the tunnel to network p. Without boxes, the network
// changes at once; otherwise, a renumbering starts (refused if another is
// in progress, or if the tunnel is inactive).
func (t *Tunnel) ChangerReseau(ctx context.Context, u *app.Utilisateur, p netip.Prefix) error {
	if err := ValiderReseau(p); err != nil {
		return err
	}
	t.renum.Lock()
	defer t.renum.Unlock()

	tx, err := t.d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	courant, ancien, err := lireReseaux(ctx, tx)
	if err != nil {
		return err
	}
	if ancien != nil {
		return ErrRenumerotationEnCours
	}
	if p == courant {
		return nil
	}
	// A lite box has no tunnel interface: it keeps its address and is not
	// waited for.
	lignes, err := tx.QueryContext(ctx, `SELECT id FROM boitiers WHERE revoque_le IS NULL AND ip_tunnel IS NOT NULL AND mode != ? ORDER BY id`, agentproto.ModeLite)
	if err != nil {
		return err
	}
	var ids []int64
	for lignes.Next() {
		var id int64
		if err := lignes.Scan(&id); err != nil {
			lignes.Close()
			return err
		}
		ids = append(ids, id)
	}
	lignes.Close()
	if err := lignes.Err(); err != nil {
		return err
	}
	if len(ids) > 0 && !t.Actif() {
		return ErrInactif
	}

	if err := ecrireTexte(ctx, tx, cleReseau, p.String()); err != nil {
		return err
	}
	if _, err := incrementerVersion(ctx, tx); err != nil {
		return err
	}
	if len(ids) == 0 {
		if err := tx.Commit(); err != nil {
			return err
		}
		t.mu.Lock()
		if t.pile != nil {
			if err := t.pile.ajouterAdresse(adresseHub(p)); err != nil {
				t.mu.Unlock()
				return err
			}
			if adresseHub(p) != adresseHub(courant) {
				t.pile.retirerAdresse(adresseHub(courant))
			}
		}
		t.mu.Unlock()
		t.renumerote(ctx, &u.ID, u.Nom, courant, p)
		return nil
	}

	if err := ecrireTexte(ctx, tx, cleReseauAncien, courant.String()); err != nil {
		return err
	}
	reservees := map[netip.Addr]bool{}
	for _, id := range ids {
		ip, err := ipLibre(ctx, tx, p, reservees)
		if err != nil {
			return err
		}
		reservees[ip] = true
		if _, err := tx.ExecContext(ctx, `UPDATE boitiers SET ip_tunnel_cible = ? WHERE id = ?`, ip.String(), id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	t.mu.Lock()
	if t.pile != nil {
		err = t.pile.ajouterAdresse(adresseHub(p))
	}
	t.mu.Unlock()
	if err != nil {
		return err
	}
	if err := t.chargerPairs(ctx); err != nil {
		return err
	}
	for _, id := range ids {
		if t.d.Agents != nil && t.d.Agents.EnLigne(id) {
			t.envoyerConfig(ctx, id)
		}
	}
	return nil
}

// Renumerotation returns the state of the renumbering in progress.
func (t *Tunnel) Renumerotation(ctx context.Context) (EtatRenumerotation, error) {
	courant, ancien, err := t.Reseaux(ctx)
	if err != nil || ancien == nil {
		return EtatRenumerotation{Nouveau: courant}, err
	}
	e := EtatRenumerotation{EnCours: true, Ancien: *ancien, Nouveau: courant}
	lignes, err := t.d.DB.QueryContext(ctx, `
		SELECT nom, ip_tunnel_cible IS NOT NULL FROM boitiers
		WHERE revoque_le IS NULL AND ip_tunnel IS NOT NULL AND mode != ? ORDER BY nom`, agentproto.ModeLite)
	if err != nil {
		return e, err
	}
	defer lignes.Close()
	for lignes.Next() {
		var nom string
		var attend bool
		if err := lignes.Scan(&nom, &attend); err != nil {
			return e, err
		}
		e.Total++
		if attend {
			e.Attente = append(e.Attente, nom)
		}
	}
	e.Faits = e.Total - len(e.Attente)
	return e, lignes.Err()
}

// brancherCrochets subscribes the tunnel to the boxes' connections and to
// their configuration acknowledgements.
func (t *Tunnel) brancherCrochets() {
	if t.d.Agents == nil {
		return
	}
	t.crochets.Do(func() {
		t.d.Agents.SurConnexion(t.surConnexion)
		t.d.Agents.SurMessage(agentproto.TTunnelOK, t.surTunnelOK)
	})
}

// surConnexion validates the switchover of a box that arrives from its
// target IP, or sends it its configuration if it is behind.
func (t *Tunnel) surConnexion(boitierID int64) {
	if !t.Actif() || t.d.Agents.Lite(boitierID) {
		return
	}
	ctx := context.Background()
	var version int64
	var ip, cible string
	err := t.d.DB.QueryRowContext(ctx, `
		SELECT tunnel_version, IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, '') FROM boitiers
		WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&version, &ip, &cible)
	if err != nil {
		log.Printf("tunnel: connexion du boîtier %d : %v", boitierID, err)
		return
	}
	if cible != "" && t.d.Agents.Adresse(boitierID).String() == cible {
		t.valider(ctx, boitierID, cible)
		return
	}
	actuelle, err := lireVersion(ctx, t.d.DB)
	if err != nil {
		log.Printf("tunnel: %v", err)
		return
	}
	courant, _, err := t.Reseaux(ctx)
	if err != nil {
		log.Printf("tunnel: %v", err)
		return
	}
	a, _ := netip.ParseAddr(ip)
	if version < actuelle || cible != "" || !courant.Contains(a) {
		t.envoyerConfig(ctx, boitierID)
	}
}

// surTunnelOK records the configuration version applied by the box.
func (t *Tunnel) surTunnelOK(boitierID int64, m agentproto.Message) {
	var ok agentproto.TunnelOK
	if err := m.Lire(&ok); err != nil {
		log.Printf("tunnel: tunnel.ok du boîtier %d : %v", boitierID, err)
		return
	}
	ctx := context.Background()
	actuelle, err := lireVersion(ctx, t.d.DB)
	if err != nil || ok.Version > actuelle {
		return
	}
	if _, err := t.d.DB.ExecContext(ctx, `UPDATE boitiers SET tunnel_version = ? WHERE id = ? AND tunnel_version < ?`,
		ok.Version, boitierID, ok.Version); err != nil {
		log.Printf("tunnel: tunnel.ok du boîtier %d : %v", boitierID, err)
	}
}

// envoyerConfig sends the box its tunnel configuration.
func (t *Tunnel) envoyerConfig(ctx context.Context, boitierID int64) {
	cfg, err := t.ConfigBoitier(ctx, boitierID)
	if err != nil {
		log.Printf("tunnel: configuration du boîtier %d : %v", boitierID, err)
		return
	}
	m, err := agentproto.Nouveau(agentproto.TTunnel, cfg)
	if err == nil {
		err = t.d.Agents.Envoyer(boitierID, m)
	}
	if err != nil {
		log.Printf("tunnel: envoi de la configuration au boîtier %d : %v", boitierID, err)
	}
}

// valider switches the box over to its target IP: address history, peer
// reduced to the new IP, then end of the renumbering if it was the last.
func (t *Tunnel) valider(ctx context.Context, boitierID int64, cible string) {
	if err := t.validerEnBase(ctx, boitierID, cible); err != nil {
		log.Printf("tunnel: bascule du boîtier %d : %v", boitierID, err)
		return
	}
	if err := t.chargerPairs(ctx); err != nil {
		log.Printf("tunnel: pairs : %v", err)
	}
	t.terminerSiFini(ctx)
}

func (t *Tunnel) validerEnBase(ctx context.Context, boitierID int64, cible string) error {
	tx, err := t.d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	courant, _, err := lireReseaux(ctx, tx)
	if err != nil {
		return err
	}
	version, err := lireVersion(ctx, tx)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE boitiers SET ip_tunnel = ip_tunnel_cible, ip_tunnel_cible = NULL, tunnel_version = MAX(tunnel_version, ?)
		WHERE id = ? AND ip_tunnel_cible = ?`, version, boitierID, cible)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	maintenant := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE boitier_ips SET au = ? WHERE boitier_id = ? AND au IS NULL`, maintenant, boitierID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO boitier_ips (boitier_id, ip, reseau, du) VALUES (?, ?, ?, ?)`,
		boitierID, cible, courant.String(), maintenant); err != nil {
		return err
	}
	return tx.Commit()
}

// terminerSiFini removes the old network when no active box is waiting
// for its switchover any more; a box turned lite is not waited for.
func (t *Tunnel) terminerSiFini(ctx context.Context) {
	t.renum.Lock()
	defer t.renum.Unlock()
	courant, ancien, err := t.Reseaux(ctx)
	if err != nil || ancien == nil {
		return
	}
	var attente int
	if err := t.d.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM boitiers WHERE revoque_le IS NULL AND ip_tunnel_cible IS NOT NULL AND mode != ?`, agentproto.ModeLite).Scan(&attente); err != nil || attente > 0 {
		return
	}
	if err := ecrireTexte(ctx, t.d.DB, cleReseauAncien, ""); err != nil {
		log.Printf("tunnel: fin de renumérotation : %v", err)
		return
	}
	t.mu.Lock()
	if t.pile != nil && adresseHub(*ancien) != adresseHub(courant) {
		t.pile.retirerAdresse(adresseHub(*ancien))
	}
	t.mu.Unlock()
	t.renumerote(ctx, nil, "système", *ancien, courant)
}

// renumerote logs and publishes the end of a renumbering.
func (t *Tunnel) renumerote(ctx context.Context, acteurID *int64, acteur string, ancien, nouveau netip.Prefix) {
	if err := journal.Ecrire(ctx, t.d.DB, acteurID, acteur, nil, "journal.tunnel_renumbered", ancien.String()+" → "+nouveau.String()); err != nil {
		log.Printf("tunnel: journal : %v", err)
	}
	t.d.Evenements.Publier(evenements.Evenement{
		Type:     evenements.TunnelRenumerote,
		ActeurID: acteurID,
		Acteur:   acteur,
		Detail:   map[string]string{"ancien": ancien.String(), "nouveau": nouveau.String()},
	})
}
