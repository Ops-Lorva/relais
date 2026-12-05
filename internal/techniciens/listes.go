package techniciens

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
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
)

// ErrBoitierInconnu : le boîtier n'existe pas ou est révoqué.
var ErrBoitierInconnu = errors.New("techniciens: boîtier inconnu")

// Liste rend les techniciens autorisés sur le boîtier, triés par
// identifiant : utilisateurs actifs qui ont un PIN, admins ou qui voient le
// site du boîtier.
func Liste(ctx context.Context, d *app.Deps, boitierID int64) ([]agentproto.Technicien, error) {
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
		u           app.Utilisateur
		identifiant sql.NullString
		scelle      []byte
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, role, tous_sites, identifiant, pin_empreinte
		FROM utilisateurs WHERE actif = 1 AND pin_empreinte IS NOT NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var candidats []candidat
	for rows.Next() {
		var c candidat
		if err := rows.Scan(&c.u.ID, &c.u.Nom, &c.u.Role, &c.u.TousSites, &c.identifiant, &c.scelle); err != nil {
			rows.Close()
			return nil, err
		}
		candidats = append(candidats, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	liste := []agentproto.Technicien{}
	for _, c := range candidats {
		if !c.u.EstAdmin() && !c.u.TousSites && siteID != nil {
			if c.u.Sites, err = sitesDe(ctx, d.DB, c.u.ID); err != nil {
				return nil, err
			}
		}
		if !auth.PeutVoirSite(&c.u, siteID) {
			continue
		}
		identifiant := c.identifiant.String
		if !c.identifiant.Valid || identifiant == "" {
			if identifiant, err = Identifiant(ctx, d, c.u.ID); err != nil {
				return nil, err
			}
		}
		clair, err := d.Cles.Ouvrir(c.scelle)
		if err != nil {
			return nil, err
		}
		var e empreinteScellee
		if err := json.Unmarshal(clair, &e); err != nil {
			return nil, err
		}
		liste = append(liste, agentproto.Technicien{
			UtilisateurID: c.u.ID, Identifiant: identifiant, Nom: c.u.Nom,
			KDF: e.KDF, Empreinte: base64.StdEncoding.EncodeToString(e.Empreinte),
		})
	}
	slices.SortFunc(liste, func(a, b agentproto.Technicien) int {
		return strings.Compare(a.Identifiant, b.Identifiant)
	})
	return liste, nil
}

// sitesDe rend les sites autorisés d'un utilisateur limité.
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

// intervalle sépare deux recalculs de toutes les listes.
const intervalle = 60 * time.Second

// service tient les acquittements des boîtiers et pousse leurs listes.
type service struct {
	d *app.Deps

	mu        sync.Mutex
	acquittes map[int64]int64 // boîtier → dernière version acquittée
	refus     map[refusCle]int
}

func nouveauService(d *app.Deps) *service {
	return &service{d: d, acquittes: map[int64]int64{}, refus: map[refusCle]int{}}
}

// brancher abonne le service aux connexions et aux messages des boîtiers.
func (s *service) brancher() {
	s.d.Agents.SurConnexion(func(boitierID int64) {
		// Le boîtier a pu perdre sa liste (réinstallation) : on la renvoie.
		s.mu.Lock()
		delete(s.acquittes, boitierID)
		s.mu.Unlock()
		if err := s.envoyer(context.Background(), boitierID); err != nil {
			log.Printf("techniciens: boîtier %d : %v", boitierID, err)
		}
	})
	s.d.Agents.SurMessage(agentproto.TTechniciensOK, s.acquitter)
	s.d.Agents.SurMessage(agentproto.TTechnicien, s.recevoir)
}

// boucle recalcule les listes à chaque tic, jusqu'à la fin de ctx.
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

// tour recalcule la liste de chaque boîtier en ligne et l'envoie si elle a
// changé ou n'a pas été acquittée.
func (s *service) tour(ctx context.Context) {
	rows, err := s.d.DB.QueryContext(ctx, `SELECT id FROM boitiers WHERE revoque_le IS NULL ORDER BY id`)
	if err != nil {
		log.Printf("techniciens: %v", err)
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
			log.Printf("techniciens: boîtier %d : %v", id, err)
		}
	}
}

// envoyer recalcule la liste du boîtier, passe à la version suivante si
// son empreinte a changé, et l'envoie sauf si cette version est acquittée.
func (s *service) envoyer(ctx context.Context, boitierID int64) error {
	liste, err := Liste(ctx, s.d, boitierID)
	if errors.Is(err, ErrBoitierInconnu) {
		return nil
	}
	if err != nil {
		return err
	}
	brut, err := json.Marshal(liste)
	if err != nil {
		return err
	}
	somme := sha256.Sum256(brut)
	empreinte := hex.EncodeToString(somme[:])
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET techniciens_version = techniciens_version + 1,
		techniciens_empreinte = ? WHERE id = ? AND techniciens_empreinte IS NOT ?`, empreinte, boitierID, empreinte); err != nil {
		return err
	}
	var version int64
	if err := s.d.DB.QueryRowContext(ctx, `SELECT techniciens_version FROM boitiers WHERE id = ?`, boitierID).Scan(&version); err != nil {
		return err
	}
	s.mu.Lock()
	acquittee := s.acquittes[boitierID] == version
	s.mu.Unlock()
	if acquittee {
		return nil
	}
	m, err := agentproto.Nouveau(agentproto.TTechniciens, agentproto.Techniciens{Version: version, Liste: liste})
	if err != nil {
		return err
	}
	return s.d.Agents.Envoyer(boitierID, m)
}

// acquitter note la version de liste que le boîtier a stockée.
func (s *service) acquitter(boitierID int64, m agentproto.Message) {
	var ok agentproto.TechniciensOK
	if err := m.Lire(&ok); err != nil {
		log.Printf("techniciens: boîtier %d : techniciens.ok illisible : %v", boitierID, err)
		return
	}
	s.mu.Lock()
	s.acquittes[boitierID] = ok.Version
	s.mu.Unlock()
}
