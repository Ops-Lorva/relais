package publication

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

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// ErrBoitierInconnu : le boîtier n'existe pas ou est révoqué.
var ErrBoitierInconnu = errors.New("publication: boîtier inconnu")

func logf(format string, args ...any) { log.Printf("publication: "+format, args...) }

// Liste rend les scripts signés publiés vers le boîtier (publication en
// cours qui le vise, par lui, son site ou un groupe en cours de son site ;
// script non retiré du catalogue), une version par
// slug : celle de la dernière publication qui vise le boîtier ; triés par
// slug.
func Liste(ctx context.Context, d *app.Deps, boitierID int64) ([]agentproto.ScriptPublie, error) {
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&site)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrBoitierInconnu
	}
	if err != nil {
		return nil, err
	}
	var siteID *int64
	var groupes []int64 // groupes en cours du site
	if site.Valid {
		siteID = &site.Int64
		rows, err := d.DB.QueryContext(ctx, `SELECT groupe_id FROM groupe_sites_en_cours WHERE site_id = ?`, site.Int64)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var g int64
			if err := rows.Scan(&g); err != nil {
				rows.Close()
				return nil, err
			}
			groupes = append(groupes, g)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	vises := map[int64]int64{} // script → dernière publication qui vise le boîtier
	rows, err := d.DB.QueryContext(ctx, `SELECT id, script_id, cible FROM publications WHERE retire_le IS NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var pub, id int64
		var cible string
		if err := rows.Scan(&pub, &id, &cible); err != nil {
			rows.Close()
			return nil, err
		}
		if lireCible(cible).contient(boitierID, siteID, groupes) {
			vises[id] = max(vises[id], pub)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	l := []agentproto.ScriptPublie{}
	if len(vises) == 0 {
		return l, nil
	}
	rows, err = d.DB.QueryContext(ctx, requeteSignes+` AND s.id IN (SELECT script_id FROM publications WHERE retire_le IS NULL)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Une version par slug : la plus récemment publiée vers ce boîtier.
	parSlug := map[string]int64{}
	for rows.Next() {
		id, p, err := scannerSigne(rows)
		if err != nil {
			return nil, err
		}
		pub := vises[id]
		if pub == 0 {
			continue
		}
		if i, ok := parSlug[p.Slug]; ok {
			if pub < i {
				continue
			}
			l = slices.DeleteFunc(l, func(q agentproto.ScriptPublie) bool { return q.Slug == p.Slug })
		}
		parSlug[p.Slug] = pub
		l = append(l, p)
	}
	slices.SortFunc(l, func(a, b agentproto.ScriptPublie) int { return strings.Compare(a.Slug, b.Slug) })
	return l, rows.Err()
}

// service tient les acquittements des boîtiers et leur pousse la clé de
// publication et la liste des scripts.
type service struct {
	d *app.Deps

	mu        sync.Mutex
	acquittes map[int64]int64  // boîtier → dernière version acquittée
	chaines   map[int64]bool   // chaîne de rotation renvoyée depuis la connexion
	isolement map[int64]string // boîtier en ligne au tunnel non fermé aux scripts → raison
	signales  map[int64]string // dernière raison journalisée et publiée, par boîtier
}

// services tient le service démarré pour chaque Deps : une publication
// faite par une page part tout de suite aux boîtiers en ligne.
var services = struct {
	sync.Mutex
	m map[*app.Deps]*service
}{m: map[*app.Deps]*service{}}

// demarrer rend le service de d, créé et abonné aux boîtiers au premier
// appel.
func demarrer(d *app.Deps) *service {
	services.Lock()
	defer services.Unlock()
	if s := services.m[d]; s != nil {
		return s
	}
	s := &service{d: d, acquittes: map[int64]int64{}, chaines: map[int64]bool{}, isolement: map[int64]string{}, signales: map[int64]string{}}
	services.m[d] = s
	if d.Agents != nil {
		s.brancher()
	}
	return s
}

func serviceDe(d *app.Deps) *service {
	services.Lock()
	defer services.Unlock()
	return services.m[d]
}

// brancher abonne le service aux connexions, aux messages des boîtiers et
// aux déplacements de boîtier.
func (s *service) brancher() {
	s.d.Agents.SurConnexion(func(boitierID int64) {
		// Le boîtier a pu perdre sa liste (réinstallation) : on la renvoie,
		// après la clé qui la vérifie.
		s.mu.Lock()
		delete(s.acquittes, boitierID)
		delete(s.chaines, boitierID)
		s.mu.Unlock()
		ctx := context.Background()
		if err := s.envoyerCles(ctx, boitierID); err != nil {
			logf("boîtier %d : %v", boitierID, err)
		}
		if err := s.envoyer(ctx, boitierID); err != nil {
			logf("boîtier %d : %v", boitierID, err)
		}
	})
	s.d.Agents.SurMessage(agentproto.TScriptsOK, s.acquitter)
	s.d.Agents.SurMessage(agentproto.TConfianceEtat, s.recevoirConfiance)
	s.d.Agents.SurMessage(agentproto.TErreur, s.recevoirErreur)
	s.d.Evenements.Abonner(func(e evenements.Evenement) {
		// Hors ligne : l'agent redira, à sa prochaine connexion, si son
		// noyau ne ferme toujours pas le tunnel. Déjà revenu en ligne : on
		// garde ce qu'il vient peut-être d'annoncer.
		if e.Type == evenements.BoitierHorsLigne && e.BoitierID != nil && !s.d.Agents.EnLigne(*e.BoitierID) {
			s.mu.Lock()
			delete(s.isolement, *e.BoitierID)
			s.mu.Unlock()
		}
		if e.Type != evenements.BoitierDeplace || e.BoitierID == nil || !s.d.Agents.EnLigne(*e.BoitierID) {
			return
		}
		if err := s.envoyer(context.Background(), *e.BoitierID); err != nil {
			logf("boîtier %d : %v", *e.BoitierID, err)
		}
	})
}

// Pousser renvoie tout de suite leur liste aux boîtiers en ligne qu'un
// changement touche (publication, retrait, script retiré du catalogue).
func Pousser(ctx context.Context, d *app.Deps) {
	if s := serviceDe(d); s != nil {
		s.tour(ctx, s.envoyer)
	}
}

// diffuserCle annonce la clé active (et sa chaîne) aux boîtiers en ligne.
func diffuserCle(d *app.Deps) {
	if s := serviceDe(d); s != nil {
		s.tour(context.Background(), s.envoyerCles)
	}
}

// tour applique f à chaque boîtier en ligne.
func (s *service) tour(ctx context.Context, f func(context.Context, int64) error) {
	rows, err := s.d.DB.QueryContext(ctx, `SELECT id FROM boitiers WHERE revoque_le IS NULL ORDER BY id`)
	if err != nil {
		logf("%v", err)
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
		if err := f(ctx, id); err != nil {
			logf("boîtier %d : %v", id, err)
		}
	}
}

// avecScripts dit si l'agent du boîtier sert les scripts (0.5.0 et
// après) : un agent plus ancien ne reçoit ni clé ni liste.
func (s *service) avecScripts(ctx context.Context, boitierID int64) (bool, error) {
	var version string
	err := s.d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && !agentproto.AgentSansScripts(version), err
}

// envoyer recalcule la liste du boîtier, passe à la version suivante si
// son empreinte a changé, et l'envoie sauf si cette version est acquittée.
func (s *service) envoyer(ctx context.Context, boitierID int64) error {
	if ok, err := s.avecScripts(ctx, boitierID); !ok {
		return err
	}
	l, err := Liste(ctx, s.d, boitierID)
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
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET scripts_version = scripts_version + 1,
		scripts_empreinte = ? WHERE id = ? AND scripts_empreinte IS NOT ?`, empreinte, boitierID, empreinte); err != nil {
		return err
	}
	var version int64
	if err := s.d.DB.QueryRowContext(ctx, `SELECT scripts_version FROM boitiers WHERE id = ?`, boitierID).Scan(&version); err != nil {
		return err
	}
	s.mu.Lock()
	acquittee := s.acquittes[boitierID] == version
	s.mu.Unlock()
	if acquittee {
		return nil
	}
	m, err := agentproto.Nouveau(agentproto.TScripts, agentproto.Scripts{Version: version, Liste: l})
	if err != nil {
		return err
	}
	return s.d.Agents.Envoyer(boitierID, m)
}

// acquitter note la version de liste que le boîtier a gardée, et les
// scripts qu'il a refusés (journalisés quand ils changent).
func (s *service) acquitter(boitierID int64, m agentproto.Message) {
	var ok agentproto.ScriptsOK
	if err := m.Lire(&ok); err != nil {
		logf("boîtier %d : scripts.ok illisible : %v", boitierID, err)
		return
	}
	s.mu.Lock()
	s.acquittes[boitierID] = ok.Version
	s.mu.Unlock()
	refuses := ok.Refuses
	if refuses == nil {
		refuses = []string{}
	}
	slices.Sort(refuses)
	brut, _ := json.Marshal(refuses)
	ctx := context.Background()
	var avant sql.NullString
	if err := s.d.DB.QueryRowContext(ctx, `SELECT scripts_refuses FROM boitiers WHERE id = ?`, boitierID).Scan(&avant); err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	if avant.String == string(brut) {
		return
	}
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET scripts_refuses = ? WHERE id = ?`, string(brut), boitierID); err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	var anciens []string
	json.Unmarshal([]byte(avant.String), &anciens)
	for _, r := range refuses {
		if !slices.Contains(anciens, r) {
			journaliser(ctx, s.d, nil, &boitierID, "publication.audit.script_refused", r)
		}
	}
}

// lireConfiance rend l'état de confiance gardé du boîtier ; connu est
// faux si le boîtier n'en a jamais remonté.
func lireConfiance(ctx context.Context, d *app.Deps, boitierID int64) (e agentproto.ConfianceEtat, connu bool, err error) {
	var brut sql.NullString
	err = d.DB.QueryRowContext(ctx, `SELECT confiance FROM boitiers WHERE id = ?`, boitierID).Scan(&brut)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, ErrBoitierInconnu
	}
	if err != nil || !brut.Valid {
		return e, false, err
	}
	return e, json.Unmarshal([]byte(brut.String), &e) == nil, nil
}

// aEnvoyer rend les clés de la chaîne qui suivent la dernière que le
// boîtier connaît ; s'il n'en connaît aucune, la seule clé active (la
// première reçue est gardée, une clé retirée ne doit pas l'être).
func aEnvoyer(ch []Cle, connues []string) []Cle {
	for i := len(ch) - 1; i >= 0; i-- {
		if slices.Contains(connues, ch[i].ID) {
			if i == len(ch)-1 {
				break
			}
			return ch[i+1:]
		}
	}
	return ch[len(ch)-1:]
}

// envoyerCles annonce au boîtier la clé active, précédée au besoin des
// clés de rotation qu'il ne connaît pas encore.
func (s *service) envoyerCles(ctx context.Context, boitierID int64) error {
	if ok, err := s.avecScripts(ctx, boitierID); !ok {
		return err
	}
	ch, err := chaine(ctx, s.d)
	if errors.Is(err, ErrPasDeCle) {
		return nil
	}
	if err != nil {
		return err
	}
	e, _, err := lireConfiance(ctx, s.d, boitierID)
	if err != nil {
		return err
	}
	return s.annoncer(boitierID, aEnvoyer(ch, e.Cles))
}

func (s *service) annoncer(boitierID int64, cles []Cle) error {
	for _, c := range cles {
		m, err := agentproto.Nouveau(agentproto.TClePublication, agentproto.ClePublication{
			ID: c.ID, Publique: c.Publique, SignatureRotation: c.RotationSignature, SigneePar: c.RotationPar})
		if err != nil {
			return err
		}
		if err := s.d.Agents.Envoyer(boitierID, m); err != nil {
			return err
		}
	}
	return nil
}

// recevoirConfiance garde l'état de confiance du boîtier (colonne de la
// fiche). Une clé de la chaîne refusée alors que le boîtier en connaît une
// plus ancienne : la chaîne lui est renvoyée, une fois par connexion. Un
// refus nouveau est journalisé et publie cle.non_reconnue.
func (s *service) recevoirConfiance(boitierID int64, m agentproto.Message) {
	var e agentproto.ConfianceEtat
	if err := m.Lire(&e); err != nil {
		logf("boîtier %d : confiance.etat illisible : %v", boitierID, err)
		return
	}
	ctx := context.Background()
	avant, _, err := lireConfiance(ctx, s.d, boitierID)
	if err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	garde := e
	rattrapage := false
	if e.Refusee != "" {
		if ch, err := chaine(ctx, s.d); err == nil {
			ids := make([]string, len(ch))
			connue := false // le boîtier connaît une clé antérieure de la chaîne
			for i, c := range ch {
				ids[i] = c.ID
				connue = connue || i < len(ch)-1 && slices.Contains(e.Cles, c.ID)
			}
			suite := aEnvoyer(ch, e.Cles)
			s.mu.Lock()
			deja := s.chaines[boitierID]
			rattrapage = !deja && connue && slices.Contains(ids, e.Refusee)
			if rattrapage {
				s.chaines[boitierID] = true
			}
			s.mu.Unlock()
			if rattrapage {
				// Refus attendu résolu par la chaîne : il n'est pas encore
				// noté, pour être signalé s'il se répète.
				garde.Refusee = ""
				if err := s.annoncer(boitierID, suite); err != nil {
					logf("boîtier %d : %v", boitierID, err)
				}
			}
		}
	}
	if garde.Cles == nil {
		garde.Cles = []string{}
	}
	brut, _ := json.Marshal(garde)
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET confiance = ? WHERE id = ?`, string(brut), boitierID); err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	if rattrapage || e.Refusee == "" || avant.Refusee == e.Refusee {
		return
	}
	var nom string
	s.d.DB.QueryRowContext(ctx, `SELECT IFNULL(nom, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&nom)
	journaliser(ctx, s.d, nil, &boitierID, "publication.audit.key_refused", e.Refusee)
	s.d.Evenements.Publier(evenements.Evenement{Type: evenements.CleNonReconnue, BoitierID: &boitierID,
		Detail: map[string]string{"nom": nom, "cle": e.Refusee}})
}

// recevoirErreur garde l'erreur scripts.reseau (tunnel non fermé aux
// scripts par le noyau du boîtier) pour la fiche ; une raison nouvelle est
// journalisée et publie scripts.isolement_reseau. Les autres erreurs sont
// laissées au journal de la passerelle.
func (s *service) recevoirErreur(boitierID int64, m agentproto.Message) {
	var e agentproto.Erreur
	if m.Lire(&e) != nil || e.Ref != agentproto.RefScriptsReseau {
		return
	}
	raison := e.Message
	if raison == "" {
		raison = "?"
	}
	if len(raison) > 256 {
		raison = raison[:256]
	}
	s.mu.Lock()
	s.isolement[boitierID] = raison
	nouvelle := s.signales[boitierID] != raison
	s.signales[boitierID] = raison
	s.mu.Unlock()
	if !nouvelle {
		return
	}
	ctx := context.Background()
	var nom string
	s.d.DB.QueryRowContext(ctx, `SELECT IFNULL(nom, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&nom)
	journaliser(ctx, s.d, nil, &boitierID, "publication.audit.network_isolation", raison)
	s.d.Evenements.Publier(evenements.Evenement{Type: evenements.IsolementReseau, BoitierID: &boitierID,
		Detail: map[string]string{"nom": nom, "raison": raison}})
}

// IsolementReseau rend pourquoi le tunnel n'est pas fermé aux scripts sur
// ce boîtier en ligne (annoncé par son agent), "" sinon.
func IsolementReseau(d *app.Deps, boitierID int64) string {
	s := serviceDe(d)
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isolement[boitierID]
}

// Etats de confiance d'un boîtier, pour sa fiche.
const (
	ConfianceInconnue = ""         // aucun état remonté (agent ancien, jamais connecté)
	ConfianceReconnue = "reconnue" // la clé active est de confiance
	ConfianceRefusee  = "refusee"  // clé refusée, à accepter sur le boîtier
	ConfianceAutre    = "autre"    // le boîtier ne connaît pas (encore) la clé active
	ConfianceSansCle  = "sans_cle" // le hub n'a pas de clé de publication
)

// EtatConfiance est la colonne « confiance » de la fiche d'un boîtier.
// Cle : la clé refusée, ou la clé active.
type EtatConfiance struct {
	Etat, Cle string
}

// Libelle rend la clé i18n de l'état.
func (e EtatConfiance) Libelle() string {
	if e.Etat == ConfianceInconnue {
		return "publication.trust.unknown"
	}
	return "publication.trust." + e.Etat
}

// Confiance rend l'état de confiance du boîtier envers la clé active.
func Confiance(ctx context.Context, d *app.Deps, boitierID int64) (EtatConfiance, error) {
	e, connu, err := lireConfiance(ctx, d, boitierID)
	if err != nil || !connu {
		return EtatConfiance{}, err
	}
	if e.Refusee != "" {
		return EtatConfiance{Etat: ConfianceRefusee, Cle: e.Refusee}, nil
	}
	c, err := CleActive(ctx, d)
	if errors.Is(err, ErrPasDeCle) {
		return EtatConfiance{Etat: ConfianceSansCle}, nil
	}
	if err != nil {
		return EtatConfiance{}, err
	}
	if slices.Contains(e.Cles, c.ID) {
		return EtatConfiance{Etat: ConfianceReconnue, Cle: c.ID}, nil
	}
	return EtatConfiance{Etat: ConfianceAutre, Cle: c.ID}, nil
}
