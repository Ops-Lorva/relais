package profils

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// intervalle separates two recomputations of all the lists.
const intervalle = 60 * time.Second

// ErrLite: a lite box (agentproto.ModeLite) takes no network profile.
var ErrLite = errors.New("profils: lite box, no network profile")

// service holds the boxes' acknowledgements and pushes their lists.
type service struct {
	d *app.Deps

	mu        sync.Mutex
	acquittes map[int64]int64 // box → last acknowledged version
}

// services holds the service started for each Deps: a modification made
// by a page goes out at once to the online boxes.
var services = struct {
	sync.Mutex
	m map[*app.Deps]*service
}{m: map[*app.Deps]*service{}}

func nouveauService(d *app.Deps) *service {
	return &service{d: d, acquittes: map[int64]int64{}}
}

// brancher subscribes the service to the boxes' connections and messages.
func (s *service) brancher() {
	services.Lock()
	services.m[s.d] = s
	services.Unlock()
	s.d.Agents.SurConnexion(func(boitierID int64) {
		// The box may have lost its list (reinstallation): we send it again.
		s.mu.Lock()
		delete(s.acquittes, boitierID)
		s.mu.Unlock()
		if err := s.envoyer(context.Background(), boitierID); err != nil {
			log.Printf("profils: boîtier %d : %v", boitierID, err)
		}
	})
	s.d.Agents.SurMessage(agentproto.TProfilsOK, s.acquitter)
	s.d.Agents.SurMessage(agentproto.TProfilEtat, s.recevoirEtat)
	s.d.Agents.SurMessage(agentproto.TProfilLocal, s.recevoirLocal)
	// The periodic state repeats the current profile: it makes up for a lost
	// profil.etat, without logging again.
	s.d.Agents.SurEtat(func(boitierID int64, e agentproto.Etat) {
		if e.Profil == nil {
			return
		}
		if err := noterProfil(context.Background(), s.d, boitierID, *e.Profil); err != nil {
			log.Printf("profils: boîtier %d : %v", boitierID, err)
		}
	})
}

// pousser sends again at once the lists affected by a modification of
// the target: the box, or all those of the site.
func pousser(ctx context.Context, d *app.Deps, c Cible) {
	services.Lock()
	s := services.m[d]
	services.Unlock()
	if s == nil {
		return
	}
	if c.BoitierID != nil {
		if d.Agents.EnLigne(*c.BoitierID) {
			if err := s.envoyer(ctx, *c.BoitierID); err != nil {
				log.Printf("profils: boîtier %d : %v", *c.BoitierID, err)
			}
		}
		return
	}
	s.tour(ctx)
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
		log.Printf("profils: %v", err)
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
			log.Printf("profils: boîtier %d : %v", id, err)
		}
	}
}

// envoyer recomputes the box's list, moves to the next version if its
// fingerprint has changed, and sends it unless this version is
// acknowledged.
func (s *service) envoyer(ctx context.Context, boitierID int64) error {
	// A lite box takes no profile: skipped, without an error.
	if s.d.Agents.Lite(boitierID) {
		return nil
	}
	ls, prevu, err := Liste(ctx, s.d, boitierID)
	if errors.Is(err, ErrIntrouvable) {
		return nil
	}
	if err != nil {
		return err
	}
	m := agentproto.Profils{Prevu: prevu, Liste: []agentproto.Profil{}}
	for _, l := range ls {
		m.Liste = append(m.Liste, l.Profil)
	}
	brut, err := json.Marshal(m)
	if err != nil {
		return err
	}
	somme := sha256.Sum256(brut)
	empreinte := hex.EncodeToString(somme[:])
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET profils_version = profils_version + 1,
		profils_empreinte = ? WHERE id = ? AND profils_empreinte IS NOT ?`, empreinte, boitierID, empreinte); err != nil {
		return err
	}
	if err := s.d.DB.QueryRowContext(ctx, `SELECT profils_version FROM boitiers WHERE id = ?`, boitierID).Scan(&m.Version); err != nil {
		return err
	}
	s.mu.Lock()
	acquittee := s.acquittes[boitierID] == m.Version
	s.mu.Unlock()
	if acquittee {
		return nil
	}
	msg, err := agentproto.Nouveau(agentproto.TProfils, m)
	if err != nil {
		return err
	}
	return s.d.Agents.Envoyer(boitierID, msg)
}

// acquitter records the list version the box has stored.
func (s *service) acquitter(boitierID int64, m agentproto.Message) {
	var ok agentproto.ProfilsOK
	if err := m.Lire(&ok); err != nil {
		log.Printf("profils: boîtier %d : profils.ok illisible : %v", boitierID, err)
		return
	}
	s.mu.Lock()
	s.acquittes[boitierID] = ok.Version
	s.mu.Unlock()
}

// recevoirEtat holds the state of the box's profile; a rollback to the
// previous one is logged (with its reason) and publishes
// boitier.profil_retour.
func (s *service) recevoirEtat(boitierID int64, m agentproto.Message) {
	var e agentproto.ProfilEtat
	if err := m.Lire(&e); err != nil {
		log.Printf("profils: boîtier %d : profil.etat illisible : %v", boitierID, err)
		return
	}
	if err := majEtat(context.Background(), s.d, boitierID, e); err != nil {
		log.Printf("profils: boîtier %d : %v", boitierID, err)
	}
}

func majEtat(ctx context.Context, d *app.Deps, boitierID int64, e agentproto.ProfilEtat) error {
	if err := noterProfil(ctx, d, boitierID, e); err != nil {
		return err
	}
	if e.Etat != "retour" && e.Etat != "echec" {
		return nil
	}
	nom, err := nomBoitier(ctx, d.DB, boitierID)
	if err != nil {
		return err
	}
	if err := journal.Ecrire(ctx, d.DB, nil, nom, &boitierID, "profiles.audit."+e.Etat, e.Nom+" · "+e.Raison); err != nil {
		return err
	}
	if e.Etat == "retour" {
		d.Evenements.Publier(evenements.Evenement{
			Type: evenements.BoitierProfilRetour, Quand: time.Now(), BoitierID: &boitierID,
			Detail: map[string]string{"profil": e.Nom, "raison": e.Raison, "precedent": e.Precedent},
		})
	}
	return nil
}

// noterProfil holds profil_actif, profil_etat and profil_etat_le.
func noterProfil(ctx context.Context, d *app.Deps, boitierID int64, e agentproto.ProfilEtat) error {
	if !slices.Contains([]string{"actif", "essai", "retour", "echec"}, e.Etat) {
		return fmt.Errorf("état de profil %q inconnu", e.Etat)
	}
	actif := e.Nom
	if e.Etat == "retour" || e.Etat == "echec" {
		actif = e.Precedent
	}
	depuis := e.Depuis
	if depuis == 0 {
		depuis = time.Now().Unix()
	}
	_, err := d.DB.ExecContext(ctx, `UPDATE boitiers SET profil_actif = ?, profil_etat = ?, profil_etat_le = ? WHERE id = ?`,
		actif, e.Etat, depuis, boitierID)
	return err
}

// recevoirLocal makes a profile modified on the box a profile of the box,
// as a new version. If the hub had also modified it during the cut, the
// box's version wins and the conflict is logged.
func (s *service) recevoirLocal(boitierID int64, m agentproto.Message) {
	var p agentproto.Profil
	if err := m.Lire(&p); err != nil {
		log.Printf("profils: boîtier %d : profil.local illisible : %v", boitierID, err)
		return
	}
	if err := profilLocal(context.Background(), s.d, boitierID, p); err != nil {
		log.Printf("profils: boîtier %d : profil.local %q : %v", boitierID, p.Nom, err)
	}
}

func profilLocal(ctx context.Context, d *app.Deps, boitierID int64, p agentproto.Profil) error {
	nom, err := nomBoitier(ctx, d.DB, boitierID)
	if err != nil {
		return err
	}
	a := Acteur{Nom: nom}
	if err := Valider(p); err != nil {
		return journal.Ecrire(ctx, d.DB, nil, nom, &boitierID, "profiles.audit.local_refused", p.Nom)
	}
	propres, err := ProfilsDuBoitier(ctx, d, boitierID)
	if err != nil {
		return err
	}
	var ancien int64
	if i := slices.IndexFunc(propres, func(l Ligne) bool { return l.Profil.Nom == p.Nom }); i >= 0 {
		courant := propres[i]
		ancien = courant.ID
		if p.Version != 0 && p.Version < courant.Profil.Version {
			if err := journal.Ecrire(ctx, d.DB, nil, nom, &boitierID, "profiles.audit.conflict",
				fmt.Sprintf("%s · v%d · v%d", p.Nom, p.Version, courant.Profil.Version)); err != nil {
				return err
			}
		}
	}
	_, err = Enregistrer(ctx, d, a, Cible{BoitierID: &boitierID}, ancien, p, "boitier")
	return err
}

// Activer asks the online box to try profile nom, confirmed by the link
// to the hub coming back.
func Activer(ctx context.Context, d *app.Deps, a Acteur, boitierID int64, nom string) error {
	if d.Agents.Lite(boitierID) {
		return ErrLite
	}
	ls, _, err := Liste(ctx, d, boitierID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(ls, func(l Ligne) bool { return l.Profil.Nom == nom }) {
		return ErrIntrouvable
	}
	m, err := agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: nom, Confirmation: "hub", Demande: time.Now().Unix()})
	if err != nil {
		return err
	}
	if err := d.Agents.Envoyer(boitierID, m); err != nil {
		return err
	}
	return journal.Ecrire(ctx, d.DB, a.ID, a.Nom, &boitierID, "profiles.audit.activated", nom)
}

// ChoisirPrevu sets the profile planned for the first boot ("": none).
func ChoisirPrevu(ctx context.Context, d *app.Deps, a Acteur, boitierID int64, nom string) error {
	if d.Agents.Lite(boitierID) {
		return ErrLite
	}
	if nom != "" {
		ls, _, err := Liste(ctx, d, boitierID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(ls, func(l Ligne) bool { return l.Profil.Nom == nom }) {
			return ErrIntrouvable
		}
	}
	var prevu any
	if nom != "" {
		prevu = nom
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE boitiers SET profil_prevu = ? WHERE id = ?`, prevu, boitierID); err != nil {
		return err
	}
	if err := journal.Ecrire(ctx, d.DB, a.ID, a.Nom, &boitierID, "profiles.audit.planned", nom); err != nil {
		return err
	}
	pousser(ctx, d, Cible{BoitierID: &boitierID})
	return nil
}

func nomBoitier(ctx context.Context, db *sql.DB, boitierID int64) (string, error) {
	var nom string
	err := db.QueryRowContext(ctx, `SELECT nom FROM boitiers WHERE id = ?`, boitierID).Scan(&nom)
	return nom, err
}

// fraicheurTunnel: a tunnel is active if its last handshake is less than
// three minutes old.
const fraicheurTunnel = 3 * time.Minute

// dernierHandshake returns the box's last WireGuard handshake, as seen
// from the hub; zero if the hub's tunnel does not say. Replaced in tests.
var dernierHandshake = func(d *app.Deps, boitierID int64) time.Time {
	t, ok := d.Tunnel.(interface {
		EtatPairs() map[int64]tunnel.EtatPair
	})
	if !ok {
		return time.Time{}
	}
	return t.EtatPairs()[boitierID].DernierHandshake
}

// "Prêt à partir" conditions, in display order: catalog keys of what is
// missing.
const (
	ManqueTunnel   = "profiles.ready.missing.tunnel"
	ManqueSite     = "profiles.ready.missing.site"
	ManqueProfil   = "profiles.ready.missing.profile"
	ManquePrevu    = "profiles.ready.missing.planned"
	ManqueReglages = "profiles.ready.missing.settings"
)

// PretAPartir returns what the box is missing to go to the customer, one
// key per point; empty: ready. Tunnel active, customer site chosen, at
// least one profile, planned profile chosen, settings applied without
// error.
func PretAPartir(ctx context.Context, d *app.Deps, boitierID int64) ([]string, error) {
	var site sql.NullInt64
	var appliques int64
	var erreur sql.NullString
	// The default site (Bureau) is not a customer site: the site is still
	// missing.
	if err := d.DB.QueryRowContext(ctx, `SELECT s.id, b.reglages_appliques, b.reglages_erreur FROM boitiers b
		LEFT JOIN sites s ON s.id = b.site_id AND s.par_defaut = 0 WHERE b.id = ?`, boitierID).
		Scan(&site, &appliques, &erreur); err != nil {
		return nil, err
	}
	ls, prevu, err := Liste(ctx, d, boitierID)
	if err != nil {
		return nil, err
	}
	courants, err := reglages.Courants(ctx, d)
	if err != nil {
		return nil, err
	}
	var manque []string
	if h := dernierHandshake(d, boitierID); h.IsZero() || time.Since(h) > fraicheurTunnel {
		manque = append(manque, ManqueTunnel)
	}
	if !site.Valid {
		manque = append(manque, ManqueSite)
	}
	if len(ls) == 0 {
		manque = append(manque, ManqueProfil)
	}
	if prevu == "" || !slices.ContainsFunc(ls, func(l Ligne) bool { return l.Profil.Nom == prevu }) {
		manque = append(manque, ManquePrevu)
	}
	if appliques < courants.Version || erreur.String != "" {
		manque = append(manque, ManqueReglages)
	}
	return manque, nil
}
