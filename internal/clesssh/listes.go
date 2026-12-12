package clesssh

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/techniciens"
)

// ErrBoitierInconnu: the box does not exist or is revoked.
var ErrBoitierInconnu = errors.New("clesssh: boîtier inconnu")

// Liste returns the keys allowed on the box, sorted by identifier then by
// fingerprint: current keys of active users who can open a console there
// (console.ouvrir and the box's site, as the jump host checks).
func Liste(ctx context.Context, d *app.Deps, boitierID int64) ([]agentproto.CleSSH, error) {
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&site)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrBoitierInconnu
	}
	if err != nil {
		return nil, err
	}
	var siteID *int64
	if site.Valid {
		siteID = &site.Int64
	}

	type candidat struct {
		u                app.Utilisateur
		ligne, empreinte string
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT u.id, u.nom, u.role, (SELECT droits FROM utilisateur_droits WHERE utilisateur_id = u.id),
		u.tous_sites, c.cle, c.empreinte
		FROM cles_ssh c JOIN utilisateurs u ON u.id = c.utilisateur_id
		WHERE u.actif = 1 AND c.retiree_le IS NULL AND c.cle IS NOT NULL AND c.empreinte IS NOT NULL
		ORDER BY u.id, c.id`)
	if err != nil {
		return nil, err
	}
	var candidats []candidat
	for rows.Next() {
		var c candidat
		if err := rows.Scan(&c.u.ID, &c.u.Nom, &c.u.Role, &c.u.Droits, &c.u.TousSites, &c.ligne, &c.empreinte); err != nil {
			rows.Close()
			return nil, err
		}
		candidats = append(candidats, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	cles := []agentproto.CleSSH{}
	sites := map[int64][]int64{}
	identifiants := map[int64]string{}
	for _, c := range candidats {
		if !c.u.Peut(droits.ConsoleOuvrir) {
			continue
		}
		if !c.u.EstAdmin() && !c.u.TousSites && siteID != nil {
			s, vu := sites[c.u.ID]
			if !vu {
				if s, err = sitesDe(ctx, d.DB, c.u.ID); err != nil {
					return nil, err
				}
				sites[c.u.ID] = s
			}
			c.u.Sites = s
		}
		if !auth.PeutVoirSite(&c.u, siteID) {
			continue
		}
		identifiant, vu := identifiants[c.u.ID]
		if !vu {
			if identifiant, err = techniciens.Identifiant(ctx, d, c.u.ID); err != nil {
				return nil, err
			}
			identifiants[c.u.ID] = identifiant
		}
		cles = append(cles, agentproto.CleSSH{
			UtilisateurID: c.u.ID, Identifiant: identifiant, Nom: c.u.Nom, Ligne: c.ligne, Empreinte: c.empreinte,
		})
	}
	slices.SortFunc(cles, func(a, b agentproto.CleSSH) int {
		if n := strings.Compare(a.Identifiant, b.Identifiant); n != 0 {
			return n
		}
		return strings.Compare(a.Empreinte, b.Empreinte)
	})
	return cles, nil
}

// sitesDe returns a limited user's allowed sites.
func sitesDe(ctx context.Context, db *sql.DB, utilisateurID int64) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT site_id FROM sites_visibles WHERE utilisateur_id = ? ORDER BY site_id`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sites []int64
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		sites = append(sites, s)
	}
	return sites, rows.Err()
}

// intervalle separates two recomputations of all the lists: a removed key
// leaves the online boxes in less than a minute.
const intervalle = 60 * time.Second

// service holds the boxes' acknowledgements and pushes their lists.
type service struct {
	d *app.Deps

	mu        sync.Mutex
	acquittes map[int64]int64 // box → last acknowledged version
}

func nouveauService(d *app.Deps) *service {
	return &service{d: d, acquittes: map[int64]int64{}}
}

// brancher subscribes the service to the boxes' connections and messages.
func (s *service) brancher() {
	s.d.Agents.SurConnexion(func(boitierID int64) {
		// The box may have lost its list (reinstallation): we send it again.
		s.mu.Lock()
		delete(s.acquittes, boitierID)
		s.mu.Unlock()
		if err := s.envoyer(context.Background(), boitierID); err != nil {
			log.Printf("clesssh: boîtier %d : %v", boitierID, err)
		}
	})
	s.d.Agents.SurMessage(agentproto.TClesSSHOK, s.acquitter)
	s.d.Agents.SurMessage(agentproto.TSSHConnexion, s.recevoir)
}

// boucle recomputes the lists at each tick, until the end of ctx.
func (s *service) boucle(ctx context.Context, tic <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tic:
			s.tour(ctx)
		}
	}
}

// tour recomputes the list of each online box and sends it if it has
// changed or has not been acknowledged.
func (s *service) tour(ctx context.Context) {
	rows, err := s.d.DB.QueryContext(ctx, `SELECT id FROM boitiers WHERE revoque_le IS NULL ORDER BY id`)
	if err != nil {
		log.Printf("clesssh: %v", err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if !s.d.Agents.EnLigne(id) {
			continue
		}
		if err := s.envoyer(ctx, id); err != nil {
			log.Printf("clesssh: boîtier %d : %v", id, err)
		}
	}
}

// envoyer recomputes the box's list, moves to the next version if its
// fingerprint has changed, and sends it unless this version is
// acknowledged.
func (s *service) envoyer(ctx context.Context, boitierID int64) error {
	// A lite box has no tech account: skipped, without an error.
	if s.d.Agents.Lite(boitierID) {
		return nil
	}
	cles, err := Liste(ctx, s.d, boitierID)
	if errors.Is(err, ErrBoitierInconnu) {
		return nil
	}
	if err != nil {
		return err
	}
	brut, err := json.Marshal(cles)
	if err != nil {
		return err
	}
	somme := sha256.Sum256(brut)
	empreinte := hex.EncodeToString(somme[:])
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET cles_version = cles_version + 1,
		cles_empreinte = ? WHERE id = ? AND cles_empreinte IS NOT ?`, empreinte, boitierID, empreinte); err != nil {
		return err
	}
	var version int64
	if err := s.d.DB.QueryRowContext(ctx, `SELECT cles_version FROM boitiers WHERE id = ?`, boitierID).Scan(&version); err != nil {
		return err
	}
	s.mu.Lock()
	acquittee := s.acquittes[boitierID] == version
	s.mu.Unlock()
	if acquittee {
		return nil
	}
	m, err := agentproto.Nouveau(agentproto.TClesSSH, agentproto.ClesSSH{Version: version, Cles: cles})
	if err != nil {
		return err
	}
	return s.d.Agents.Envoyer(boitierID, m)
}

// acquitter records the list version the box has stored.
func (s *service) acquitter(boitierID int64, m agentproto.Message) {
	var ok agentproto.ClesSSHOK
	if err := m.Lire(&ok); err != nil {
		log.Printf("clesssh: boîtier %d : cles_ssh.ok illisible : %v", boitierID, err)
		return
	}
	s.mu.Lock()
	s.acquittes[boitierID] = ok.Version
	s.mu.Unlock()
}
