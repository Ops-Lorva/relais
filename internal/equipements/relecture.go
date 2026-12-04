package equipements

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/stockagedistant"
)

// Relectures automatiques (décision 5).
const (
	periodeRelecture = 15 * time.Minute // console libre : une relecture par rôle
	pasPlanificateur = time.Minute
)

// rolesRelus : rôles relus sur un équipement connu, dans cet ordre.
var rolesRelus = []string{manifeste.RoleInventaire, manifeste.RoleInventaireStockage}

// verrou sérialise les lancements (planificateur et Relire) : le contrôle
// « boîtier libre » et l'inscription de l'exécution ne se croisent pas.
var verrou sync.Mutex

// cible est la connexion par laquelle relire.
type cible struct {
	boitierID int64
	connexion string
	famille   string // "" : inconnue, toutes les familles connues
}

// Demarrer lance, jusqu'à l'annulation de ctx, le planificateur des
// relectures (décision 5) : à la première réponse d'une console sans
// équipement connu, après chaque exécution sur l'équipement (hors
// relectures), et toutes les 15 min console libre ; une à la fois par
// boîtier, jamais pendant une session au clavier, une exécution ou une
// opération préparée.
func Demarrer(ctx context.Context, d *app.Deps) {
	p := nouveauPlanificateur(d)
	go func() {
		t := time.NewTicker(pasPlanificateur)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				p.tour(ctx, now)
			}
		}
	}()
}

// Relire lance sur l'équipement le script publié du rôle
// (manifeste.RoleInventaire, RoleInventaireStockage) par
// executions.ScriptDeRole et LancerSysteme, par sa meilleure connexion
// (port console de son boîtier, sinon adresse déclarée, sinon lue) ;
// params : ceux du script (supprimer pour inventaire-stockage). Un
// identifiant du coffre ne part que vers une connexion déclarée. Rend
// l'id de l'exécution ; ErrIndisponible si le boîtier est hors ligne ou
// occupé (exécution, session au clavier, opération préparée) ou sans
// script du rôle.
func Relire(ctx context.Context, d *app.Deps, equipementID int64, role string, params map[string]string) (string, error) {
	c, err := cibleDe(ctx, d, equipementID)
	if err != nil {
		return "", err
	}
	if c.boitierID == 0 {
		return "", fmt.Errorf("%w : aucune connexion", ErrIndisponible)
	}
	verrou.Lock()
	defer verrou.Unlock()
	return lancer(ctx, d, nil, c, role, params, time.Now())
}

// RelirePour relit l'équipement à la demande de u (« Relire » d'une page) :
// admin ou technicien du site de l'équipement seulement (ErrInterdit),
// mêmes contrôles que Relire, mais l'exécution est attribuée à u
// (executions.LancerPour : lance_par, journal), sans identifiant du coffre.
// Équipement invisible pour u : ErrIndisponible.
func RelirePour(ctx context.Context, d *app.Deps, u *app.Utilisateur, equipementID int64, role string) (string, error) {
	e, visible, err := lireEquipement(ctx, d, u, equipementID)
	if err != nil {
		return "", err
	}
	if !visible {
		return "", fmt.Errorf("%w : équipement inconnu", ErrIndisponible)
	}
	var site *int64
	if e.SiteID.Valid {
		site = &e.SiteID.Int64
	}
	if !PeutRelire(u, site) {
		return "", ErrInterdit
	}
	c, err := cibleDe(ctx, d, equipementID)
	if err != nil {
		return "", err
	}
	if c.boitierID == 0 {
		return "", fmt.Errorf("%w : aucune connexion", ErrIndisponible)
	}
	verrou.Lock()
	defer verrou.Unlock()
	return lancer(ctx, d, u, c, role, nil, time.Now())
}

// PeutRelire dit si u peut demander une relecture d'un équipement du site
// siteID : admin, ou technicien du site (tous sites, ou ce site
// nommément ; sans site : admin seulement). Même règle que
// stockagedistant.RelirePour.
func PeutRelire(u *app.Utilisateur, siteID *int64) bool {
	switch {
	case u == nil:
		return false
	case u.EstAdmin():
		return true
	case u.Role != "technicien":
		return false
	case u.TousSites:
		return true
	default:
		return siteID != nil && slices.Contains(u.Sites, *siteID)
	}
}

// cibleDe choisit la connexion d'une relecture de l'équipement : son port
// console s'il y est encore le dernier vu, sinon ses adresses (déclarées
// d'abord), un boîtier en ligne de préférence. boitierID 0 : aucune.
func cibleDe(ctx context.Context, d *app.Deps, equipementID int64) (cible, error) {
	var famille string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(famille, '') FROM equipements WHERE id = ? AND candidat = 0`, equipementID).Scan(&famille)
	if errors.Is(err, sql.ErrNoRows) {
		return cible{}, fmt.Errorf("%w : équipement inconnu", ErrIndisponible)
	}
	if err != nil {
		return cible{}, err
	}
	var l []cible
	if err := parcourir(ctx, d, `SELECT c.boitier_id, CASE WHEN c.type = 'console' THEN 'console:' || c.port_id ELSE c.type || ':' || c.adresse END
		FROM equipement_connexions c JOIN boitiers b ON b.id = c.boitier_id
		WHERE c.equipement_id = ? AND b.revoque_le IS NULL AND (
			(c.type = 'console' AND EXISTS (SELECT 1 FROM ports_console p WHERE p.boitier_id = c.boitier_id AND p.port_id = c.port_id)
				AND c.vu_le = (SELECT MAX(x.vu_le) FROM equipement_connexions x WHERE x.type = 'console' AND x.boitier_id = c.boitier_id AND x.port_id = c.port_id))
			OR (c.type IN ('ssh', 'telnet') AND c.adresse IS NOT NULL))
		ORDER BY c.type = 'console' DESC, c.declaree DESC, c.vu_le DESC`, []any{equipementID}, func(rows *sql.Rows) error {
		x := cible{famille: famille}
		if err := rows.Scan(&x.boitierID, &x.connexion); err != nil {
			return err
		}
		l = append(l, x)
		return nil
	}); err != nil {
		return cible{}, err
	}
	for _, x := range l {
		if d.Agents.EnLigne(x.boitierID) {
			return x, nil
		}
	}
	if len(l) > 0 {
		return l[0], nil
	}
	return cible{}, nil
}

// lancer lance la relecture du rôle sur la cible si le boîtier est en
// ligne et libre ; verrou tenu. u nil : relecture automatique
// (LancerSysteme, identifiant du coffre vers une connexion déclarée) ;
// sinon à la demande de u (LancerPour, attribuée à u, sans identifiant).
func lancer(ctx context.Context, d *app.Deps, u *app.Utilisateur, c cible, role string, params map[string]string, now time.Time) (string, error) {
	if !d.Agents.EnLigne(c.boitierID) {
		return "", fmt.Errorf("%w : boîtier hors ligne", ErrIndisponible)
	}
	port, _ := strings.CutPrefix(c.connexion, "console:")
	if port == c.connexion {
		port = ""
	}
	if occupe, err := boitierOccupe(ctx, d, c.boitierID, port, now); err != nil {
		return "", err
	} else if occupe {
		return "", fmt.Errorf("%w : boîtier occupé", ErrIndisponible)
	}
	scriptID, err := scriptPour(ctx, d, c.boitierID, role, c.famille)
	if errors.Is(err, executions.ErrAucunScript) {
		return "", fmt.Errorf("%w (%w)", ErrIndisponible, err)
	}
	if err != nil {
		return "", err
	}
	var id string
	if u != nil {
		id, err = executions.LancerPour(ctx, d, u, c.boitierID, scriptID, params, c.connexion)
		if errors.Is(err, executions.ErrRefuse) {
			return "", ErrInterdit
		}
	} else {
		var identifiant int64
		if identifiant, err = identifiantPour(ctx, d, c.boitierID, c.connexion, port, scriptID); err != nil {
			return "", err
		}
		id, err = executions.LancerSysteme(ctx, d, c.boitierID, scriptID, params, identifiant, c.connexion, executions.DeclencheurSysteme)
	}
	for _, x := range []error{executions.ErrHorsLigne, executions.ErrAgentAncien, executions.ErrNonPublie, executions.ErrIntrouvable} {
		if errors.Is(err, x) {
			return "", fmt.Errorf("%w (%w)", ErrIndisponible, err)
		}
	}
	return id, err
}

// boitierOccupe dit si une relecture gênerait : exécution en cours sur le
// boîtier (relecture comprise : une à la fois), opération préparée lancée
// (stockagedistant.OperationLancee), session ouverte au clavier sur le
// port.
func boitierOccupe(ctx context.Context, d *app.Deps, boitierID int64, port string, now time.Time) (bool, error) {
	if lancee, err := stockagedistant.OperationLancee(ctx, d, boitierID, now); err != nil || lancee {
		return lancee, err
	}
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM executions WHERE boitier_id = ? AND etat IN ('preparation', 'encours'))
		+ (SELECT COUNT(*) FROM sessions_terminal WHERE boitier_id = ? AND fin IS NULL AND ? != '' AND port_id = ?)`,
		boitierID, boitierID, port, port).Scan(&n)
	return n > 0, err
}

// scriptPour rend le script du rôle publié vers le boîtier pour la
// famille ; famille inconnue : la première famille connue servie.
func scriptPour(ctx context.Context, d *app.Deps, boitierID int64, role, famille string) (int64, error) {
	familles := manifeste.FamillesConnues
	if famille != "" {
		familles = []string{famille}
	}
	for _, f := range familles {
		id, err := executions.ScriptDeRole(ctx, d, boitierID, role, f)
		if !errors.Is(err, executions.ErrAucunScript) {
			return id, err
		}
	}
	return 0, executions.ErrAucunScript
}

// identifiantPour choisit l'identifiant du coffre d'une relecture : aucun
// si le script n'en prend pas ou si la connexion n'est pas déclarée ;
// sinon le dernier utilisé sur cette connexion du boîtier s'il est encore
// de sa portée, ou le plus proche du boîtier (port, boîtier, site,
// global).
func identifiantPour(ctx context.Context, d *app.Deps, boitierID int64, connexion, port string, scriptID int64) (int64, error) {
	var brut string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(manifeste, '') FROM scripts WHERE id = ?`, scriptID).Scan(&brut); err != nil {
		return 0, err
	}
	m, err := manifeste.Lire([]byte(brut))
	if err != nil {
		return 0, nil
	}
	prend := false
	for _, p := range m.Parametres {
		prend = prend || p.Type == "identifiant"
	}
	if !prend || connexion == "" {
		return 0, nil
	}
	if ok, err := executions.ConnexionDeclaree(ctx, d, boitierID, connexion); err != nil || !ok {
		return 0, err
	}
	const portee = `SELECT i.id FROM identifiants i, boitiers b WHERE b.id = ? AND i.retire_le IS NULL AND (
		i.portee = 'global' OR (i.portee = 'site' AND i.site_id = b.site_id) OR (i.portee = 'boitier' AND i.boitier_id = b.id)
		OR (i.portee = 'port' AND i.boitier_id = b.id AND ? != '' AND i.port_id = ?))`
	var id int64
	err = d.DB.QueryRowContext(ctx, portee+` AND i.id = (SELECT identifiant_id FROM executions WHERE boitier_id = ? AND connexion = ?
		AND identifiant_id IS NOT NULL ORDER BY debut DESC, rowid DESC LIMIT 1)`, boitierID, port, port, boitierID, connexion).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = d.DB.QueryRowContext(ctx, portee+` ORDER BY CASE i.portee WHEN 'port' THEN 0 WHEN 'boitier' THEN 1 WHEN 'site' THEN 2 ELSE 3 END, i.id LIMIT 1`,
			boitierID, port, port).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// cleRelecture : une relecture (boîtier, connexion, rôle).
type cleRelecture struct {
	boitierID       int64
	connexion, role string
}

// planificateur tient les dernières tentatives (en mémoire : un hub
// redémarré relit une fois) et les relectures dues après une exécution.
type planificateur struct {
	d      *app.Deps
	essais map[cleRelecture]time.Time
	// forcees : équipements à relire après une exécution, depuis quand ;
	// chaque rôle tenté depuis les libère.
	forcees map[int64]time.Time
	vu      int64 // fin d'exécution la plus récente déjà vue
	vues    map[string]bool
}

func nouveauPlanificateur(d *app.Deps) *planificateur {
	return &planificateur{d: d, essais: map[cleRelecture]time.Time{}, forcees: map[int64]time.Time{}, vu: time.Now().Unix(), vues: map[string]bool{}}
}

// prevue est une relecture envisagée à ce tour.
type prevue struct {
	cible
	equipementID int64     // 0 : console sans équipement connu
	forcee       time.Time // zéro : relecture périodique ou console nouvelle
}

// due dit si le rôle est à relire : jamais tenté, tenté il y a plus de
// periodeRelecture, ou avant l'exécution qui force la relecture.
func (p *planificateur) due(x prevue, role string, now time.Time) bool {
	dernier, ok := p.essais[cleRelecture{x.boitierID, x.connexion, role}]
	return !ok || now.Sub(dernier) >= periodeRelecture || dernier.Before(x.forcee)
}

// tour lance au plus une relecture par boîtier : d'abord celles dues
// après une exécution, puis les consoles nouvelles, puis les consoles
// libres relues il y a plus de periodeRelecture.
func (p *planificateur) tour(ctx context.Context, now time.Time) {
	if err := p.noterFins(ctx, now); err != nil {
		log.Printf("equipements: exécutions terminées : %v", err)
		return
	}
	var l []prevue
	for id, depuis := range p.forcees {
		c, err := cibleDe(ctx, p.d, id)
		if err != nil || c.boitierID == 0 {
			delete(p.forcees, id)
			continue
		}
		l = append(l, prevue{c, id, depuis})
	}
	if err := parcourir(ctx, p.d, `SELECT p.boitier_id, p.port_id FROM ports_console p JOIN boitiers b ON b.id = p.boitier_id
		WHERE b.revoque_le IS NULL AND p.repond = 1 AND p.adaptateur = 1 AND NOT EXISTS (SELECT 1 FROM equipement_connexions c
			WHERE c.type = 'console' AND c.boitier_id = p.boitier_id AND c.port_id = p.port_id)
		ORDER BY p.boitier_id, p.port_id`, nil, func(rows *sql.Rows) error {
		var x prevue
		var port string
		if err := rows.Scan(&x.boitierID, &port); err != nil {
			return err
		}
		x.connexion = "console:" + port
		l = append(l, x)
		return nil
	}); err != nil {
		log.Printf("equipements: consoles nouvelles : %v", err)
		return
	}
	if err := parcourir(ctx, p.d, `SELECT c.equipement_id, c.boitier_id, c.port_id, IFNULL(e.famille, '') FROM equipement_connexions c
		JOIN equipements e ON e.id = c.equipement_id JOIN boitiers b ON b.id = c.boitier_id
		JOIN ports_console p ON p.boitier_id = c.boitier_id AND p.port_id = c.port_id
		WHERE c.type = 'console' AND e.candidat = 0 AND b.revoque_le IS NULL AND p.repond = 1 AND p.adaptateur = 1
			AND c.vu_le = (SELECT MAX(x.vu_le) FROM equipement_connexions x WHERE x.type = 'console' AND x.boitier_id = c.boitier_id AND x.port_id = c.port_id)
		ORDER BY c.boitier_id, c.port_id`, nil, func(rows *sql.Rows) error {
		var x prevue
		var port string
		if err := rows.Scan(&x.equipementID, &x.boitierID, &port, &x.famille); err != nil {
			return err
		}
		x.connexion = "console:" + port
		l = append(l, x)
		return nil
	}); err != nil {
		log.Printf("equipements: consoles connues : %v", err)
		return
	}

	servis := map[int64]bool{}
	for _, x := range l {
		if servis[x.boitierID] || !p.d.Agents.EnLigne(x.boitierID) {
			continue
		}
		roles := rolesRelus
		if x.equipementID == 0 {
			roles = rolesRelus[:1]
		}
		for _, role := range roles {
			cle := cleRelecture{x.boitierID, x.connexion, role}
			if !p.due(x, role, now) {
				continue
			}
			verrou.Lock()
			id, err := lancer(ctx, p.d, nil, x.cible, role, nil, now)
			verrou.Unlock()
			if errors.Is(err, executions.ErrAucunScript) {
				p.essais[cle] = now
				continue
			}
			if err != nil {
				if !errors.Is(err, ErrIndisponible) {
					log.Printf("equipements: relecture %s sur %s du boîtier %d : %v", role, x.connexion, x.boitierID, err)
				}
				servis[x.boitierID] = true
				break
			}
			p.essais[cle] = now
			servis[x.boitierID] = true
			log.Printf("equipements: relecture %s (%s) sur %s du boîtier %d", role, id, x.connexion, x.boitierID)
			break
		}
		if !x.forcee.IsZero() && !slices.ContainsFunc(roles, func(r string) bool {
			dernier, ok := p.essais[cleRelecture{x.boitierID, x.connexion, r}]
			return !ok || dernier.Before(x.forcee)
		}) {
			delete(p.forcees, x.equipementID)
		}
	}
}

// noterFins relève les exécutions terminées depuis le dernier tour, hors
// relectures, et marque à relire depuis now l'équipement de chacune (lié
// par ses lignes, sinon par sa connexion).
func (p *planificateur) noterFins(ctx context.Context, now time.Time) error {
	type fin struct {
		id, connexion string
		boitierID     int64
		siteID        sql.NullInt64
		fin           int64
		equipementID  sql.NullInt64
	}
	var l []fin
	if err := parcourir(ctx, p.d, `SELECT e.id, IFNULL(e.connexion, ''), e.boitier_id, e.site_id, e.fin,
		(SELECT x.equipement_id FROM equipement_executions x WHERE x.execution_id = e.id)
		FROM executions e WHERE e.fin IS NOT NULL AND e.fin >= ? AND IFNULL(e.declencheur, '') != ?`,
		[]any{p.vu, executions.DeclencheurSysteme}, func(rows *sql.Rows) error {
			var x fin
			if err := rows.Scan(&x.id, &x.connexion, &x.boitierID, &x.siteID, &x.fin, &x.equipementID); err != nil {
				return err
			}
			l = append(l, x)
			return nil
		}); err != nil {
		return err
	}
	vu := p.vu
	for _, x := range l {
		vu = max(vu, x.fin)
	}
	vues := map[string]bool{}
	for _, x := range l {
		if x.fin == vu {
			vues[x.id] = true
		}
		if p.vues[x.id] {
			continue
		}
		id := x.equipementID.Int64
		if !x.equipementID.Valid {
			tx, err := p.d.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				return err
			}
			id, err = resoudre(ctx, tx, origine{boitierID: x.boitierID, siteID: x.siteID, connexion: x.connexion})
			tx.Rollback()
			if err != nil {
				return err
			}
		}
		if id != 0 {
			p.forcees[id] = now
		}
	}
	if vu != p.vu {
		p.vues = vues
	} else {
		for k := range vues {
			p.vues[k] = true
		}
	}
	p.vu = vu
	return nil
}
