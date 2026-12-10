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

// ErrBoitierInconnu: the box does not exist or is revoked.
var ErrBoitierInconnu = errors.New("publication: boîtier inconnu")

func logf(format string, args ...any) { log.Printf("publication: "+format, args...) }

// Liste returns the signed scripts published to the box (current
// publication that targets it, through itself, its site or a current
// group of its site; script not removed from the catalog), one version per
// slug: that of the last publication that targets the box; sorted by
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
	var groupes []int64 // current groups of the site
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
	vises := map[int64]int64{} // script → last publication that targets the box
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
	// One version per slug: the one most recently published to this box.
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

// service holds the boxes' acknowledgements and pushes the publishing key
// and the list of scripts to them.
type service struct {
	d *app.Deps

	mu        sync.Mutex
	acquittes map[int64]int64  // box → last acknowledged version
	chaines   map[int64]bool   // rotation chain sent again since the connection
	isolement map[int64]string // online box whose tunnel is not closed to scripts → reason
	signales  map[int64]string // last reason logged and published, per box
}

// services holds the service started for each Deps: a publication made by
// a page goes out at once to the online boxes.
var services = struct {
	sync.Mutex
	m map[*app.Deps]*service
}{m: map[*app.Deps]*service{}}

// demarrer returns d's service, created and subscribed to the boxes on
// the first call.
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

// brancher subscribes the service to the connections, to the boxes'
// messages and to box moves.
func (s *service) brancher() {
	s.d.Agents.SurConnexion(func(boitierID int64) {
		// The box may have lost its list (reinstallation): we send it again,
		// after the key that verifies it.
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
		// Offline: the agent will say again, at its next connection, if its
		// kernel still does not close the tunnel. Already back online: we keep
		// what it may have just announced.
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

// Pousser sends their list again at once to the online boxes a change
// affects (publication, removal, script removed from the catalog).
func Pousser(ctx context.Context, d *app.Deps) {
	if s := serviceDe(d); s != nil {
		s.tour(ctx, s.envoyer)
	}
}

// diffuserCle announces the active key (and its chain) to the online
// boxes.
func diffuserCle(d *app.Deps) {
	if s := serviceDe(d); s != nil {
		s.tour(context.Background(), s.envoyerCles)
	}
}

// tour applies f to each online box.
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

// avecScripts says whether the box's agent serves the scripts (0.5.0 and
// later): an older agent receives neither key nor list.
func (s *service) avecScripts(ctx context.Context, boitierID int64) (bool, error) {
	// A lite box runs no script and verifies no signature.
	if s.d.Agents.Lite(boitierID) {
		return false, nil
	}
	var version string
	err := s.d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && !agentproto.AgentSansScripts(version), err
}

// envoyer recomputes the box's list, moves to the next version if its
// fingerprint has changed, and sends it unless this version is
// acknowledged.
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

// acquitter records the list version the box kept, and the scripts it
// refused (logged when they change).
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

// lireConfiance returns the box's kept trust state; connu is false if the
// box has never reported one.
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

// aEnvoyer returns the keys of the chain that follow the last one the box
// knows; if it knows none, the only active key (the first received is
// kept, a removed key must not be).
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

// envoyerCles announces the active key to the box, preceded if needed by
// the rotation keys it does not know yet.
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

// recevoirConfiance keeps the box's trust state (column of the sheet). A
// key of the chain refused while the box knows an older one: the chain is
// sent to it again, once per connection. A new refusal is logged and
// publishes cle.non_reconnue.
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
			connue := false // the box knows an earlier key of the chain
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
				// Expected refusal resolved by the chain: it is not recorded yet, so as
				// to be reported if it repeats.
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

// recevoirErreur keeps the scripts.reseau error (tunnel not closed to
// scripts by the box's kernel) for the sheet; a new reason is logged and
// publishes scripts.isolement_reseau. The other errors are left to the
// gateway's log.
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

// IsolementReseau returns why the tunnel is not closed to scripts on this
// online box (announced by its agent), "" otherwise.
func IsolementReseau(d *app.Deps, boitierID int64) string {
	s := serviceDe(d)
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isolement[boitierID]
}

// Trust states of a box, for its sheet.
const (
	ConfianceInconnue = ""         // no state reported (old agent, never connected)
	ConfianceReconnue = "reconnue" // the active key is trusted
	ConfianceRefusee  = "refusee"  // key refused, to be accepted on the box
	ConfianceAutre    = "autre"    // the box does not know the active key (yet)
	ConfianceSansCle  = "sans_cle" // the hub has no publishing key
)

// EtatConfiance is the "confiance" column of a box's sheet. Cle: the
// refused key, or the active key.
type EtatConfiance struct {
	Etat, Cle string
}

// Libelle returns the i18n key of the state.
func (e EtatConfiance) Libelle() string {
	if e.Etat == ConfianceInconnue {
		return "publication.trust.unknown"
	}
	return "publication.trust." + e.Etat
}

// Confiance returns the box's trust state towards the active key.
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
