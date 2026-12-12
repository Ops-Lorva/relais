package techniciens

import (
	"context"
	"crypto/rand"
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
	"github.com/Ops-Lorva/relais/internal/pin"
)

// ErrBoitierInconnu: the box does not exist or is revoked.
var ErrBoitierInconnu = errors.New("techniciens: boîtier inconnu")

// Liste returns the technicians authorised on the box, sorted by
// identifier: active users who have a PIN, admins or who see the box's
// site.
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
		cles, err := clesSecurite(ctx, d, c.u.ID)
		if err != nil {
			return nil, err
		}
		liste = append(liste, agentproto.Technicien{
			UtilisateurID: c.u.ID, Identifiant: identifiant, Nom: c.u.Nom,
			KDF: e.KDF, Empreinte: base64.StdEncoding.EncodeToString(e.Empreinte), Cles: cles,
		})
	}
	slices.SortFunc(liste, func(a, b agentproto.Technicien) int {
		return strings.Compare(a.Identifiant, b.Identifiant)
	})
	return liste, nil
}

// clesSecurite returns the user's access keys, by age; none if the hub
// does not manage them.
func clesSecurite(ctx context.Context, d *app.Deps, utilisateurID int64) ([]agentproto.CleSecurite, error) {
	if d.Cfg.RPID == "" {
		return nil, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT credential_id, cle_publique FROM passkeys WHERE utilisateur_id = ? AND retiree_le IS NULL ORDER BY id`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []agentproto.CleSecurite
	for rows.Next() {
		var id, publique []byte
		if err := rows.Scan(&id, &publique); err != nil {
			return nil, err
		}
		l = append(l, agentproto.CleSecurite{ID: base64.StdEncoding.EncodeToString(id), Publique: base64.StdEncoding.EncodeToString(publique)})
	}
	return l, rows.Err()
}

// ListePour returns the list to send to the box, without a version: for
// an agent that can verify them (agentproto.AgentSansPINBoitier false),
// hashes wrapped by the box's own key, key attached; for an older agent,
// the common hash, as before (E1 of the v1 audit).
func ListePour(ctx context.Context, d *app.Deps, boitierID int64) (agentproto.Techniciens, error) {
	liste, err := Liste(ctx, d, boitierID)
	if err != nil {
		return agentproto.Techniciens{}, err
	}
	var version string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&version); err != nil {
		return agentproto.Techniciens{}, err
	}
	if agentproto.AgentSansPINBoitier(version) {
		return agentproto.Techniciens{Liste: liste, RP: d.Cfg.RPID}, nil
	}
	cle, err := cleBoitier(ctx, d, boitierID)
	if err != nil {
		return agentproto.Techniciens{}, err
	}
	for i := range liste {
		e, err := base64.StdEncoding.DecodeString(liste[i].Empreinte)
		if err != nil {
			return agentproto.Techniciens{}, err
		}
		liste[i].Empreinte = base64.StdEncoding.EncodeToString(pin.Envelopper(cle, e))
	}
	return agentproto.Techniciens{Liste: liste, Enveloppe: true, Cle: base64.StdEncoding.EncodeToString(cle), RP: d.Cfg.RPID}, nil
}

// cleBoitier returns the box's own key, drawn and sealed at first need.
func cleBoitier(ctx context.Context, d *app.Deps, boitierID int64) ([]byte, error) {
	var scellee []byte
	if err := d.DB.QueryRowContext(ctx, `SELECT cle_pin FROM boitiers WHERE id = ?`, boitierID).Scan(&scellee); err != nil {
		return nil, err
	}
	if len(scellee) > 0 {
		return d.Cles.Ouvrir(scellee)
	}
	cle := make([]byte, pin.TailleCleBoitier)
	if _, err := rand.Read(cle); err != nil {
		return nil, err
	}
	scellee, err := d.Cles.Sceller(cle)
	if err != nil {
		return nil, err
	}
	// Two simultaneous sends: the first key set wins.
	if _, err := d.DB.ExecContext(ctx, `UPDATE boitiers SET cle_pin = ? WHERE id = ? AND cle_pin IS NULL`, scellee, boitierID); err != nil {
		return nil, err
	}
	if err := d.DB.QueryRowContext(ctx, `SELECT cle_pin FROM boitiers WHERE id = ?`, boitierID).Scan(&scellee); err != nil {
		return nil, err
	}
	return d.Cles.Ouvrir(scellee)
}

// sitesDe returns the authorised sites of a limited user.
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

// intervalle separates two recomputations of all the lists.
const intervalle = 60 * time.Second

// service holds the boxes' acknowledgements and pushes their lists.
type service struct {
	d *app.Deps

	mu        sync.Mutex
	acquittes map[int64]int64          // box → last acknowledged version
	refus     map[int64]map[string]int // box → identifier → refusals in a row
	budgets   map[budgetCle]*budget    // events published per box and type
	// maintenant gives the time of the event budgets; replaceable by the
	// tests.
	maintenant func() time.Time
}

func nouveauService(d *app.Deps) *service {
	return &service{d: d, acquittes: map[int64]int64{}, refus: map[int64]map[string]int{}, budgets: map[budgetCle]*budget{},
		maintenant: time.Now}
}

// brancher subscribes the service to the boxes' connections and messages.
func (s *service) brancher() {
	s.d.Agents.SurConnexion(func(boitierID int64) {
		// The box may have lost its list (reinstallation): we send it again.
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

// envoyer recomputes the box's list, moves to the next version if its
// fingerprint has changed, and sends it unless this version is
// acknowledged.
func (s *service) envoyer(ctx context.Context, boitierID int64) error {
	// A lite box has neither PIN nor technician mode: skipped, without an
	// error.
	if s.d.Agents.Lite(boitierID) {
		return nil
	}
	l, err := ListePour(ctx, s.d, boitierID)
	if errors.Is(err, ErrBoitierInconnu) {
		return nil
	}
	if err != nil {
		return err
	}
	brut, err := json.Marshal(l)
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
	l.Version = version
	m, err := agentproto.Nouveau(agentproto.TTechniciens, l)
	if err != nil {
		return err
	}
	return s.d.Agents.Envoyer(boitierID, m)
}

// acquitter records the list version the box has stored.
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
