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

// intervalle sépare deux recalculs de toutes les listes.
const intervalle = 60 * time.Second

// service tient les acquittements des boîtiers et pousse leurs listes.
type service struct {
	d *app.Deps

	mu        sync.Mutex
	acquittes map[int64]int64 // boîtier → dernière version acquittée
}

// services tient le service démarré pour chaque Deps : une modification
// faite par une page part tout de suite aux boîtiers en ligne.
var services = struct {
	sync.Mutex
	m map[*app.Deps]*service
}{m: map[*app.Deps]*service{}}

func nouveauService(d *app.Deps) *service {
	return &service{d: d, acquittes: map[int64]int64{}}
}

// brancher abonne le service aux connexions et aux messages des boîtiers.
func (s *service) brancher() {
	services.Lock()
	services.m[s.d] = s
	services.Unlock()
	s.d.Agents.SurConnexion(func(boitierID int64) {
		// Le boîtier a pu perdre sa liste (réinstallation) : on la renvoie.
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
	// L'état périodique répète le profil courant : il rattrape un
	// profil.etat perdu, sans journaliser de nouveau.
	s.d.Agents.SurEtat(func(boitierID int64, e agentproto.Etat) {
		if e.Profil == nil {
			return
		}
		if err := noterProfil(context.Background(), s.d, boitierID, *e.Profil); err != nil {
			log.Printf("profils: boîtier %d : %v", boitierID, err)
		}
	})
}

// pousser renvoie tout de suite les listes touchées par une modification
// de la cible : le boîtier, ou tous ceux du site.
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

// envoyer recalcule la liste du boîtier, passe à la version suivante si
// son empreinte a changé, et l'envoie sauf si cette version est acquittée.
func (s *service) envoyer(ctx context.Context, boitierID int64) error {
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

// acquitter note la version de liste que le boîtier a stockée.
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

// recevoirEtat tient l'état du profil du boîtier ; un retour au précédent
// est journalisé (avec sa raison) et publie boitier.profil_retour.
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

// noterProfil tient profil_actif, profil_etat et profil_etat_le.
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

// recevoirLocal fait d'un profil modifié sur le boîtier un profil du
// boîtier, en nouvelle version. Si le hub l'avait aussi modifié pendant
// la coupure, la version du boîtier gagne et le conflit est journalisé.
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

// Activer demande au boîtier en ligne d'essayer le profil nom, confirmé
// par le retour du lien au hub.
func Activer(ctx context.Context, d *app.Deps, a Acteur, boitierID int64, nom string) error {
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

// ChoisirPrevu fixe le profil prévu au premier démarrage ("" : aucun).
func ChoisirPrevu(ctx context.Context, d *app.Deps, a Acteur, boitierID int64, nom string) error {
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

// fraicheurTunnel : un tunnel est actif si son dernier handshake date de
// moins de trois minutes.
const fraicheurTunnel = 3 * time.Minute

// dernierHandshake rend le dernier handshake WireGuard du boîtier, vu du
// hub ; zéro si le tunnel du hub ne le dit pas. Remplacé en test.
var dernierHandshake = func(d *app.Deps, boitierID int64) time.Time {
	t, ok := d.Tunnel.(interface {
		EtatPairs() map[int64]tunnel.EtatPair
	})
	if !ok {
		return time.Time{}
	}
	return t.EtatPairs()[boitierID].DernierHandshake
}

// Conditions de « prêt à partir », dans l'ordre d'affichage : clés de
// catalogue de ce qui manque.
const (
	ManqueTunnel   = "profiles.ready.missing.tunnel"
	ManqueSite     = "profiles.ready.missing.site"
	ManqueProfil   = "profiles.ready.missing.profile"
	ManquePrevu    = "profiles.ready.missing.planned"
	ManqueReglages = "profiles.ready.missing.settings"
)

// PretAPartir rend ce qui manque au boîtier pour partir chez le client,
// une clé par point ; vide : prêt. Tunnel actif, site client choisi, au
// moins un profil, profil prévu choisi, réglages appliqués sans erreur.
func PretAPartir(ctx context.Context, d *app.Deps, boitierID int64) ([]string, error) {
	var site sql.NullInt64
	var appliques int64
	var erreur sql.NullString
	// Le site par défaut (Bureau) n'est pas un site client : le site
	// manque encore.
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
