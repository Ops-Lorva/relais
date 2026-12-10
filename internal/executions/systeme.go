package executions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
)

// Triggers of an execution launched by the hub without a user
// (executions.declencheur column; origine stays "hub").
const (
	DeclencheurClient  = "client"  // prepared operation launched by the customer
	DeclencheurSysteme = "systeme" // automatic launch (role script)
)

// Refusals of LancerSysteme.
var (
	// ErrIntrouvable: box, script or execution unknown or invisible.
	ErrIntrouvable = errors.New("executions: introuvable")
	ErrDemande     = errors.New("executions: demande invalide")
	ErrHorsLigne   = errors.New("executions: boîtier hors ligne")
	ErrAgentAncien = errors.New("executions: agent sans scripts")
	ErrNonPublie   = errors.New("executions: script non publié vers ce boîtier")
	ErrPublic      = errors.New("executions: script réservé aux techniciens")
	ErrNonDeclaree = errors.New("executions: connexion non déclarée sur le boîtier")
	ErrIdentifiant = errors.New("executions: identifiant hors de la portée du boîtier")
	errNonMonte    = errors.New("executions: Register non appelé")
)

var motifConnexion = regexp.MustCompile(`^(console:[A-Za-z0-9._-]{1,64}|(ssh|telnet):[A-Za-z0-9.:%\[\]_-]{1,253})$`)

// hubs: the hub mounted by Register for each Deps.
var (
	hubsMu sync.Mutex
	hubs   = map[*app.Deps]*hub{}
)

func monter(d *app.Deps, h *hub) {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	hubs[d] = h
}

func hubDe(d *app.Deps) *hub {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	return hubs[d]
}

// LancerSysteme launches signed script scriptID on the box without a
// user: prepared operation (origin DeclencheurClient, customer-public
// script) or automatic reread (DeclencheurSysteme, script carrying a
// role). The script must be published to the box (never an unpublished
// script for automatic use, decision 4). params: values of the manifest's
// parameters, without secrets (file: name, and <id>_md5, <id>_taille; the
// files are prepared by the caller). identifiantID (0: none) fills in the
// first credential parameter; it requires a connection declared on the
// box (console port, device read from the box or the site, connection
// marked declared: never a candidate nor a discovery, without exception)
// and a credential of its scope. The secrets only live in memory until
// execution.lancer. Returns the execution's id, tracked like the others
// (history, execution.echec event without an actor).
func LancerSysteme(ctx context.Context, d *app.Deps, boitierID, scriptID int64, params map[string]string, identifiantID int64, connexion, origine string) (string, error) {
	if origine != DeclencheurClient && origine != DeclencheurSysteme {
		return "", fmt.Errorf("%w : déclencheur %q", ErrDemande, origine)
	}
	return lancerHub(ctx, d, nil, boitierID, scriptID, params, identifiantID, connexion, origine)
}

// lancerHub launches a script without a form: without a user
// (LancerSysteme, origin = trigger) or at u's request (LancerPour, empty
// origin, execution attributed to u).
func lancerHub(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID, scriptID int64, params map[string]string, identifiantID int64, connexion, origine string) (string, error) {
	h := hubDe(d)
	if h == nil {
		return "", errNonMonte
	}
	var b boitier
	var site sql.NullInt64
	var version string
	err := d.DB.QueryRowContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(b.version_agent, '') FROM boitiers b WHERE b.id = ? AND b.revoque_le IS NULL`, boitierID).
		Scan(&b.ID, &b.Nom, &site, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrIntrouvable
	}
	if err != nil {
		return "", err
	}
	if site.Valid {
		b.siteID = &site.Int64
	}
	if u != nil && !peutLancerPour(u, b.siteID) {
		return "", ErrRefuse
	}
	if agentproto.AgentSansScripts(version) {
		return "", ErrAgentAncien
	}
	if !d.Agents.EnLigne(b.ID) {
		return "", ErrHorsLigne
	}
	s, err := lireScript(ctx, d, scriptID)
	if err != nil {
		return "", err
	}
	sp, err := publication.ScriptSigne(ctx, d, s.ID)
	if err != nil {
		return "", fmt.Errorf("%w : %v", ErrIntrouvable, err)
	}
	if ok, err := publieVers(ctx, d, b.ID, sp); err != nil {
		return "", err
	} else if !ok {
		return "", ErrNonPublie
	}
	if origine == DeclencheurClient && sp.Public != "client" {
		return "", ErrPublic
	}
	if (origine == DeclencheurSysteme || u != nil) && len(s.m.Roles) == 0 {
		return "", fmt.Errorf("%w : script sans rôle", ErrDemande)
	}
	if connexion != "" && !motifConnexion.MatchString(connexion) {
		return "", fmt.Errorf("%w : connexion %q", ErrDemande, connexion)
	}
	if u != nil && identifiantID == 0 {
		// A human's request: same credential as the automatic reread, to a
		// declared connection only.
		if identifiantID, err = IdentifiantPour(ctx, d, b.ID, s.ID, connexion); err != nil {
			return "", err
		}
	}
	l := agentproto.ExecutionLancer{ID: nouvelID(), Script: sp, Params: map[string]string{}, Secrets: map[string]string{},
		Connexion: connexion, Origine: agentproto.OrigineHub}
	if origine == DeclencheurClient {
		l.Origine = agentproto.OrigineClient
	}
	var lancePar any
	acteurID, acteur, detail := (*int64)(nil), "système", " ("+origine+")"
	if u != nil {
		l.UtilisateurID, lancePar = u.ID, u.ID
		acteurID, acteur, detail = &u.ID, u.Nom, ""
	}
	gardes := map[string]string{}
	champIdentifiant := ""
	types := map[string]string{}
	for _, p := range s.m.Parametres {
		types[p.ID] = p.Type
		if p.Type == "identifiant" && champIdentifiant == "" {
			champIdentifiant = p.ID
		}
	}
	for k, v := range params {
		base, suffixe := k, ""
		for _, x := range []string{"_md5", "_taille"} {
			if nom, ok := strings.CutSuffix(k, x); ok && types[nom] == "fichier" {
				base, suffixe = nom, x
			}
		}
		switch t := types[base]; {
		case t == "" || t == "identifiant" || t == "mot_de_passe" || strings.HasPrefix(k, "_") || strings.ContainsRune(v, 0):
			return "", fmt.Errorf("%w : paramètre %q", ErrDemande, k)
		case suffixe == "":
			gardes[k] = v
		}
		l.Params[k] = v
	}
	if identifiantID != 0 {
		if champIdentifiant == "" {
			return "", fmt.Errorf("%w : script sans identifiant", ErrDemande)
		}
		declaree, err := connexionDeclaree(ctx, d, b, connexion)
		if err != nil {
			return "", err
		}
		if !declaree {
			return "", ErrNonDeclaree
		}
		if origine == DeclencheurSysteme {
			// Automatic reread: never the global one (IdentifiantPour).
			var portee string
			if err := d.DB.QueryRowContext(ctx, `SELECT portee FROM identifiants WHERE id = ?`, identifiantID).Scan(&portee); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return "", err
			}
			if portee == identifiants.PorteeGlobal {
				return "", ErrIdentifiant
			}
		}
		port, _ := strings.CutPrefix(connexion, "console:")
		if port == connexion {
			port = ""
		}
		sec, err := identifiants.SecretsPour(ctx, d, u, b.ID, port, identifiantID, l.ID+" "+sp.Slug+" "+sp.Version)
		if errors.Is(err, identifiants.ErrRefuse) {
			return "", ErrIdentifiant
		}
		if err != nil {
			return "", err
		}
		for k, x := range sec {
			l.Secrets[agentproto.VariableIdentifiant(champIdentifiant, k)] = x
		}
		clear(sec)
	}
	brut, _ := json.Marshal(gardes)
	var identifiant any
	if identifiantID != 0 {
		identifiant = identifiantID
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO executions (id, boitier_id, site_id, script_id, slug, version, local, lance_par, origine, declencheur,
		params, identifiant_id, connexion, etat, etapes, debut) VALUES (?, ?, ?, ?, ?, ?, 0, ?, 'hub', ?, ?, ?, ?, ?, '[]', ?)`,
		l.ID, b.ID, b.siteID, s.ID, sp.Slug, sp.Version, lancePar, nulSiVide(origine), string(brut), identifiant, nulSiVide(connexion),
		EtatEnCours, time.Now().Unix()); err != nil {
		clear(l.Secrets)
		return "", err
	}
	if err := journal.Ecrire(ctx, d.DB, acteurID, acteur, &b.ID, "executions.audit.started", l.ID+" "+sp.Slug+" "+sp.Version+detail); err != nil {
		log.Printf("executions: journal : %v", err)
	}
	e := &execution{id: l.ID, boitierID: b.ID, script: sp.Slug + " " + sp.Version, lanceur: u, envoi: &l, etat: EtatEnCours,
		attente: map[int64]bool{}, etapes: map[int]agentproto.ExecutionEtat{}, signal: make(chan struct{})}
	h.inscrire(e)
	h.demarrer(e, dureeMax(s.m))
	return l.ID, nil
}

// IdentifiantPour chooses the vault credential of a role script on the
// device, automatic reread as well as a human's request (LancerPour):
// none if the script does not take one or if the connection is not
// declared on the box (decision of 04/12: discovery declares nothing);
// otherwise the last one used on this connection of the box if it is
// still within its scope, or the closest to the box (port, box, site).
// Never a global one, even last used: it only goes out chosen by a human
// at launch (red team J6: a device plugged into a console would harvest
// it). 0: none.
func IdentifiantPour(ctx context.Context, d *app.Deps, boitierID, scriptID int64, connexion string) (int64, error) {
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
	if ok, err := ConnexionDeclaree(ctx, d, boitierID, connexion); err != nil || !ok {
		return 0, err
	}
	port, _ := strings.CutPrefix(connexion, "console:")
	if port == connexion {
		port = ""
	}
	const portee = `SELECT i.id FROM identifiants i, boitiers b WHERE b.id = ? AND i.retire_le IS NULL AND (
		(i.portee = 'site' AND i.site_id = b.site_id) OR (i.portee = 'boitier' AND i.boitier_id = b.id)
		OR (i.portee = 'port' AND i.boitier_id = b.id AND ? != '' AND i.port_id = ?))`
	var id int64
	err = d.DB.QueryRowContext(ctx, portee+` AND i.id = (SELECT identifiant_id FROM executions WHERE boitier_id = ? AND connexion = ?
		AND identifiant_id IS NOT NULL ORDER BY debut DESC, rowid DESC LIMIT 1)`, boitierID, port, port, boitierID, connexion).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = d.DB.QueryRowContext(ctx, portee+` ORDER BY CASE i.portee WHEN 'port' THEN 0 WHEN 'boitier' THEN 1 ELSE 2 END, i.id LIMIT 1`,
			boitierID, port, port).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// ErrAucunScript: no script published to the box carries the role for
// the family.
var ErrAucunScript = errors.New("executions: aucun script de ce rôle pour cette famille")

// ScriptDeRole returns the id of the signed script, published to the box,
// that carries the role (manifeste.RoleInventaire…) for the device family
// (empty: any family, the family no longer being known without an
// inventory), of highest version (decision 4); ErrAucunScript otherwise.
// Never a script not published to this box.
func ScriptDeRole(ctx context.Context, d *app.Deps, boitierID int64, role, famille string) (int64, error) {
	publies, err := publication.Liste(ctx, d, boitierID)
	if errors.Is(err, publication.ErrBoitierInconnu) {
		return 0, ErrAucunScript
	}
	if err != nil {
		return 0, err
	}
	var choisi script
	for _, p := range publies {
		s, err := scannerScript(d.DB.QueryRowContext(ctx, requeteScripts+` AND s.slug = ? AND s.version = ? ORDER BY s.id DESC LIMIT 1`, p.Slug, p.Version))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			log.Printf("executions: script %s@%s : %v", p.Slug, p.Version, err)
			continue
		}
		if !s.m.ARole(role) || (famille != "" && !s.m.PourFamille(famille)) {
			continue
		}
		if choisi.ID == 0 || manifeste.ComparerVersions(s.Version, choisi.Version) > 0 {
			choisi = s
		}
	}
	if choisi.ID == 0 {
		return 0, ErrAucunScript
	}
	return choisi.ID, nil
}

// publieVers says whether version sp is published to the box.
func publieVers(ctx context.Context, d *app.Deps, boitierID int64, sp agentproto.ScriptPublie) (bool, error) {
	l, err := publication.Liste(ctx, d, boitierID)
	if err != nil {
		return false, err
	}
	for _, p := range l {
		if p.Slug == sp.Slug && p.Version == sp.Version {
			return true, nil
		}
	}
	return false, nil
}

// ConnexionDeclaree says whether the connection is declared on box
// boitierID (vault rule, see connexionDeclaree); false for an unknown or
// revoked box.
func ConnexionDeclaree(ctx context.Context, d *app.Deps, boitierID int64, connexion string) (bool, error) {
	var b boitier
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT id, site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&b.ID, &site)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if site.Valid {
		b.siteID = &site.Int64
	}
	return connexionDeclaree(ctx, d, b, connexion)
}

// connexionDeclaree says whether the connection is declared on the box:
// one of its console ports, or an address from declarees. A scan
// candidate, a CDP/LLDP neighbour, a merely discovered connection or the
// management address alone never are.
func connexionDeclaree(ctx context.Context, d *app.Deps, b boitier, connexion string) (bool, error) {
	typ, cible, ok := strings.Cut(connexion, ":")
	if !ok || cible == "" {
		return false, nil
	}
	if typ == "console" {
		var n int
		err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = ?`, b.ID, cible).Scan(&n)
		return n > 0, err
	}
	a, err := netip.ParseAddr(cible)
	if err != nil {
		return false, nil
	}
	l, err := declarees(ctx, d, b)
	return slices.Contains(l, typ+":"+a.String()), err
}

// declarees returns the network connections ("ssh:<adresse>",
// "telnet:<adresse>") declared on the box, the only targets of a vault
// credential except for the admin, with its consoles (decision of 04/12,
// 0.7 redesign): non-removed addresses of connexions_declarees, added by
// hand on this box (connexions.Declarees). Neither the inventory, nor a
// read name, nor the management address declare anything.
func declarees(ctx context.Context, d *app.Deps, b boitier) ([]string, error) {
	return connexions.Declarees(ctx, d, b.ID)
}
