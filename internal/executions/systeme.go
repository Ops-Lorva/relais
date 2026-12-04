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
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
)

// Déclencheurs d'une exécution lancée par le hub sans utilisateur
// (colonne executions.declencheur ; origine reste « hub »).
const (
	DeclencheurClient  = "client"  // opération préparée lancée par le client
	DeclencheurSysteme = "systeme" // relecture automatique (script de rôle)
)

// Refus de LancerSysteme.
var (
	// ErrIntrouvable : boîtier, script ou exécution inconnus ou invisibles.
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

// hubs : le hub monté par Register pour chaque Deps ; sources : les
// listes posées par equipements.
var (
	hubsMu  sync.Mutex
	hubs    = map[*app.Deps]*hub{}
	sources = map[*app.Deps]SourceEquipements{}
)

// SourceEquipements porte ce que le paquet equipements fournit aux
// formulaires de lancement : connexions (ports console, équipements du
// site, candidats « à identifier »), interfaces et VLAN lus sur un
// équipement, avec l'heure de la lecture. executions n'importe pas
// equipements, qui lance ses relectures par LancerSysteme :
// equipements.Register pose ses fonctions par DefinirSource. Un champ nil :
// pas de liste. Equipement rend l'équipement joint par la connexion du
// boîtier, vu par u (0 : aucun) ; Relire relit l'équipement au nom de u
// (admin ou technicien du site, exécution attribuée à u).
type SourceEquipements struct {
	Connexions func(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) ([]formulaire.Option, error)
	Interfaces func(ctx context.Context, d *app.Deps, equipementID int64, filtre string) ([]formulaire.Option, time.Time, error)
	VLANs      func(ctx context.Context, d *app.Deps, equipementID int64) ([]formulaire.Option, time.Time, error)
	Equipement func(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, connexion string) (int64, error)
	Relire     func(ctx context.Context, d *app.Deps, u *app.Utilisateur, equipementID int64) (string, error)
}

// DefinirSource pose les listes d'equipements pour d.
func DefinirSource(d *app.Deps, s SourceEquipements) {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	sources[d] = s
}

// SourceDe rend les listes posées pour d (zéro : aucune).
func SourceDe(d *app.Deps) SourceEquipements {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	return sources[d]
}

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

// LancerSysteme lance sans utilisateur le script signé scriptID sur le
// boîtier : opération préparée (origine DeclencheurClient, script public
// client) ou relecture automatique (DeclencheurSysteme, script portant un
// rôle). Le script doit être publié vers le boîtier (jamais un script non
// publié pour un usage automatique, décision 4). params : valeurs des
// paramètres du manifeste, sans secret (fichier : nom, et <id>_md5,
// <id>_taille ; les fichiers sont préparés par l'appelant). identifiantID
// (0 : aucun) remplit le premier paramètre identifiant ; il exige une
// connexion déclarée sur le boîtier (port console, équipement lu du
// boîtier ou du site, connexion marquée déclarée : jamais un candidat ni
// une découverte, sans exception) et un identifiant de sa portée. Les
// secrets ne vivent qu'en mémoire jusqu'à execution.lancer. Rend l'id de
// l'exécution, suivie comme les autres (historique, événement
// execution.echec sans acteur).
func LancerSysteme(ctx context.Context, d *app.Deps, boitierID, scriptID int64, params map[string]string, identifiantID int64, connexion, origine string) (string, error) {
	if origine != DeclencheurClient && origine != DeclencheurSysteme {
		return "", fmt.Errorf("%w : déclencheur %q", ErrDemande, origine)
	}
	return lancerHub(ctx, d, nil, boitierID, scriptID, params, identifiantID, connexion, origine)
}

// lancerHub lance un script sans formulaire : sans utilisateur
// (LancerSysteme, origine = déclencheur) ou à la demande de u
// (LancerPour, origine vide, exécution attribuée à u).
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
		// Demande d'un humain : même identifiant que la relecture
		// automatique, vers une connexion déclarée seulement.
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
			// Relecture automatique : jamais le global (IdentifiantPour).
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

// IdentifiantPour choisit l'identifiant du coffre d'un script de rôle sur
// l'équipement, relecture automatique comme demande d'un humain
// (LancerPour) : aucun si le script n'en prend pas ou si la connexion
// n'est pas déclarée sur le boîtier (décision du 04/12 : la découverte ne
// déclare rien) ; sinon le dernier utilisé sur cette connexion du boîtier
// s'il est encore de sa portée, ou le plus proche du boîtier (port,
// boîtier, site). Jamais un global, même dernier utilisé : il ne part que
// choisi par un humain au lancement (red team J6 : un appareil branché
// sur une console le récolterait). 0 : aucun.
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

// ErrAucunScript : aucun script publié vers le boîtier ne porte le rôle
// pour la famille.
var ErrAucunScript = errors.New("executions: aucun script de ce rôle pour cette famille")

// ScriptDeRole rend l'id du script signé, publié vers le boîtier, qui
// porte le rôle (manifeste.RoleInventaire…) pour la famille d'équipement,
// de plus haute version (décision 4) ; ErrAucunScript sinon. Jamais un
// script non publié vers ce boîtier.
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
		if !s.m.ARole(role) || !s.m.PourFamille(famille) {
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

// publieVers dit si la version sp est publiée vers le boîtier.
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

// ConnexionDeclaree dit si la connexion est déclarée sur le boîtier
// boitierID (règle du coffre, voir connexionDeclaree) ; faux pour un
// boîtier inconnu ou révoqué. equipements s'en sert pour garder déclarée
// la connexion d'une exécution qui l'était déjà, jamais une adresse lue.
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

// connexionDeclaree dit si la connexion est déclarée sur le boîtier :
// l'un de ses ports console, ou une adresse de declarees. Un candidat du
// scan, un voisin CDP/LLDP, une connexion seulement découverte ou
// l'adresse de gestion seule ne le sont jamais.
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

// declarees rend les connexions réseau (« ssh:<adresse> »,
// « telnet:<adresse> ») déclarées sur le boîtier, seules cibles d'un
// identifiant du coffre hors admin (décision du 04/12) : connexions
// marquées declaree (ajoutées par un humain ; une adresse lue dans les
// lignes @ d'un équipement ne l'est jamais) d'un équipement lu (non candidat) du
// boîtier ou de son site, et adresses des candidats ajoutés à la main sur
// le site ou le boîtier, non retirés, en ssh comme en telnet. L'adresse de
// gestion seule ne déclare rien.
func declarees(ctx context.Context, d *app.Deps, b boitier) ([]string, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT c.type, c.adresse FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
		WHERE c.declaree = 1 AND e.candidat = 0 AND c.type IN ('ssh', 'telnet') AND c.adresse IS NOT NULL
			AND (c.boitier_id = ? OR e.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))
		UNION ALL SELECT t.type, c.adresse FROM candidats c, (SELECT 'ssh' AS type UNION ALL SELECT 'telnet') t
		WHERE c.source = 'manuel' AND c.retire_le IS NULL AND (c.boitier_id = ? OR (c.site_id IS NOT NULL AND c.site_id = ?))`,
		b.ID, b.ID, b.siteID, b.ID, b.siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var typ, adresse string
		if err := rows.Scan(&typ, &adresse); err != nil {
			return nil, err
		}
		a, err := netip.ParseAddr(adresse)
		if err != nil {
			continue
		}
		if v := typ + ":" + a.String(); !slices.Contains(l, v) {
			l = append(l, v)
		}
	}
	return l, rows.Err()
}
