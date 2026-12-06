package identifiants

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Portées d'un identifiant. PorteeGlobal ne vaut plus que pour les lignes
// d'avant la 0.7, archivées par la migration 730 : jamais proposées,
// jamais ouvertes, rangées dans un site par l'admin (ranger.go). On ne
// crée plus que des identifiants de site ; ceux de boîtier et de port
// existants restent utilisables.
const (
	PorteeGlobal  = "global"
	PorteeSite    = "site"
	PorteeBoitier = "boitier"
	PorteePort    = "port"
)

// champs relie les clés rendues par Secrets aux colonnes scellées (et aux
// champs des formulaires, de même nom).
var champs = []struct{ Cle, Colonne string }{
	{agentproto.ChampUser, "utilisateur"},
	{agentproto.ChampPass, "mdp"},
	{agentproto.ChampEnable, "enable"},
	{agentproto.ChampCleSSH, "cle_ssh"},
	{agentproto.ChampSNMP, "snmp"},
}

// Identifiant décrit un identifiant du coffre, sans ses valeurs. SiteID,
// BoitierID et Port ne valent que pour leur portée (port : BoitierID et
// Port).
type Identifiant struct {
	ID                int64
	Nom, Portee       string
	SiteID, BoitierID int64
	Port              string
	// Lecture seule : libellé de la cible, site effectif (celui du
	// boîtier pour un boîtier ou un port ; nil : global ou sans site),
	// colonnes définies (non vides).
	Cible   string
	site    *int64
	Definis map[string]bool
}

// nettoyer contrôle nom, portée et cible, et remet à zéro les cibles hors
// portée.
func (i *Identifiant) nettoyer(ctx context.Context, d *app.Deps) error {
	i.Nom = strings.TrimSpace(i.Nom)
	if i.Nom == "" {
		return ErrNomVide
	}
	var q string
	var args []any
	switch i.Portee {
	case PorteeSite:
		i.BoitierID, i.Port = 0, ""
		q, args = `SELECT COUNT(*) FROM sites WHERE id = ?`, []any{i.SiteID}
	case PorteeBoitier:
		i.SiteID, i.Port = 0, ""
		q, args = `SELECT COUNT(*) FROM boitiers WHERE id = ? AND revoque_le IS NULL`, []any{i.BoitierID}
	case PorteePort:
		i.SiteID = 0
		q, args = `SELECT COUNT(*) FROM ports_console p JOIN boitiers b ON b.id = p.boitier_id
			WHERE p.boitier_id = ? AND p.port_id = ? AND b.revoque_le IS NULL`, []any{i.BoitierID, i.Port}
	default:
		return ErrPortee
	}
	var n int
	if err := d.DB.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrPortee
	}
	return nil
}

// cibles rend les colonnes site_id, boitier_id, port_id (NULL hors portée).
func (i *Identifiant) cibles() (any, any, any) {
	var site, boitier, port any
	if i.SiteID != 0 {
		site = i.SiteID
	}
	if i.BoitierID != 0 {
		boitier = i.BoitierID
	}
	if i.Port != "" {
		port = i.Port
	}
	return site, boitier, port
}

// creer enregistre un identifiant de site ; v : valeurs par clé
// (agentproto.Champ…), vides ignorées. Toute autre portée : ErrPortee.
func creer(ctx context.Context, d *app.Deps, u *app.Utilisateur, i Identifiant, v map[string]string) (int64, error) {
	if i.Portee != PorteeSite {
		return 0, ErrPortee
	}
	return inserer(ctx, d, u, i, v)
}

// inserer enregistre un identifiant de toute portée sauf global (creer ;
// les tests s'en servent pour les portées boîtier et port d'avant la 0.7).
func inserer(ctx context.Context, d *app.Deps, u *app.Utilisateur, i Identifiant, v map[string]string) (int64, error) {
	if err := i.nettoyer(ctx, d); err != nil {
		return 0, err
	}
	site, boitier, port := i.cibles()
	maintenant := time.Now().Unix()
	cols := []string{"nom", "portee", "site_id", "boitier_id", "port_id", "cree_par", "cree_le", "modifie_le"}
	args := []any{i.Nom, i.Portee, site, boitier, port, u.ID, maintenant, maintenant}
	for _, c := range champs {
		if v[c.Cle] == "" {
			continue
		}
		b, err := d.Cles.Sceller([]byte(v[c.Cle]))
		if err != nil {
			return 0, err
		}
		cols, args = append(cols, c.Colonne), append(args, b)
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO identifiants (`+strings.Join(cols, ", ")+`) VALUES (?`+
		strings.Repeat(", ?", len(cols)-1)+`)`, args...)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err == nil {
		ecrireJournal(ctx, d, u, i, "journal.credential_created")
	}
	return id, err
}

// modifier change nom, portée et cible ; une valeur vide de v garde la
// valeur scellée, une clé de effacer la retire. Une valeur remplacée ou
// effacée passe dans identifiants_historique, scellée, avec la date et
// l'auteur ; une valeur postée égale à l'ancienne ne change rien.
func modifier(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, i Identifiant, v map[string]string, effacer []string) error {
	if _, err := lire(ctx, d, id); err != nil {
		return err
	}
	if err := i.nettoyer(ctx, d); err != nil {
		return err
	}
	cols := make([]string, len(champs))
	anciens := make([][]byte, len(champs))
	dest := make([]any, len(champs))
	for k, c := range champs {
		cols[k], dest[k] = c.Colonne, &anciens[k]
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `SELECT `+strings.Join(cols, ", ")+` FROM identifiants WHERE id = ?`, id).Scan(dest...); err != nil {
		return err
	}
	site, boitier, port := i.cibles()
	maintenant := time.Now().Unix()
	sets := []string{"nom = ?", "portee = ?", "site_id = ?", "boitier_id = ?", "port_id = ?", "modifie_le = ?"}
	args := []any{i.Nom, i.Portee, site, boitier, port, maintenant}
	for k, c := range champs {
		switch {
		case v[c.Cle] != "":
			if len(anciens[k]) > 0 {
				clair, err := d.Cles.Ouvrir(anciens[k])
				if err != nil {
					return fmt.Errorf("identifiants: %d, %s illisible", id, c.Colonne) // jamais la valeur
				}
				pareil := string(clair) == v[c.Cle]
				clear(clair)
				if pareil {
					continue
				}
			}
			b, err := d.Cles.Sceller([]byte(v[c.Cle]))
			if err != nil {
				return err
			}
			sets, args = append(sets, c.Colonne+" = ?"), append(args, b)
		case slices.Contains(effacer, c.Cle) && len(anciens[k]) > 0:
			sets = append(sets, c.Colonne+" = NULL")
		default:
			continue
		}
		if len(anciens[k]) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO identifiants_historique (identifiant_id, champ, valeur, remplace_le, remplace_par, remplace_par_nom)
			VALUES (?, ?, ?, ?, ?, ?)`, id, c.Colonne, anciens[k], maintenant, u.ID, u.Nom); err != nil {
			return err
		}
	}
	args = append(args, id)
	if _, err := tx.ExecContext(ctx, `UPDATE identifiants SET `+strings.Join(sets, ", ")+` WHERE id = ? AND retire_le IS NULL`, args...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	ecrireJournal(ctx, d, u, i, "journal.credential_updated")
	return nil
}

// retirer retire un identifiant (retire_le) ; sa ligne reste.
func retirer(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	i, err := lire(ctx, d, id)
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE identifiants SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), id); err != nil {
		return err
	}
	ecrireJournal(ctx, d, u, i, "journal.credential_retired")
	return nil
}

// selection lit les identifiants non retirés et non archivés (jamais un
// global), avec leur cible.
const selection = `SELECT i.id, i.nom, i.portee, IFNULL(i.site_id, 0), IFNULL(i.boitier_id, 0), IFNULL(i.port_id, ''),
	COALESCE(s.nom, b.nom || IFNULL(' · ' || NULLIF(p.nom, ''), '') || IFNULL(' · ' || i.port_id, ''), ''),
	CASE WHEN i.portee = 'site' THEN i.site_id ELSE b.site_id END,
	i.utilisateur IS NOT NULL, i.mdp IS NOT NULL, i.enable IS NOT NULL, i.cle_ssh IS NOT NULL, i.snmp IS NOT NULL
	FROM identifiants i
	LEFT JOIN sites s ON i.portee = 'site' AND s.id = i.site_id
	LEFT JOIN boitiers b ON b.id = i.boitier_id
	LEFT JOIN ports_console p ON i.portee = 'port' AND p.boitier_id = i.boitier_id AND p.port_id = i.port_id
	WHERE i.retire_le IS NULL AND i.archive_le IS NULL AND i.portee != 'global'`

func scanner(rows interface{ Scan(...any) error }) (Identifiant, error) {
	var i Identifiant
	var site sql.NullInt64
	def := make([]bool, len(champs))
	dest := []any{&i.ID, &i.Nom, &i.Portee, &i.SiteID, &i.BoitierID, &i.Port, &i.Cible, &site}
	for k := range def {
		dest = append(dest, &def[k])
	}
	if err := rows.Scan(dest...); err != nil {
		return i, err
	}
	if site.Valid {
		i.site = &site.Int64
	}
	i.Definis = map[string]bool{}
	for k, c := range champs {
		i.Definis[c.Colonne] = def[k]
	}
	return i, nil
}

// lire rend l'identifiant id s'il n'est pas retiré.
func lire(ctx context.Context, d *app.Deps, id int64) (Identifiant, error) {
	i, err := scanner(d.DB.QueryRowContext(ctx, selection+` AND i.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return i, ErrIntrouvable
	}
	return i, err
}

// lister rend les identifiants du site visibles par u, par nom : ceux du
// site et ceux des boîtiers (et de leurs ports) qui y sont aujourd'hui.
func lister(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64) ([]Identifiant, error) {
	rows, err := d.DB.QueryContext(ctx, selection+` AND CASE WHEN i.portee = 'site' THEN i.site_id ELSE b.site_id END = ?
		ORDER BY i.nom COLLATE NOCASE, i.id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Identifiant
	for rows.Next() {
		i, err := scanner(rows)
		if err != nil {
			return nil, err
		}
		if visible(u, i) {
			l = append(l, i)
		}
	}
	return l, rows.Err()
}

// visible : droits du site de l'identifiant.
func visible(u *app.Utilisateur, i Identifiant) bool {
	return u != nil && auth.PeutVoirSite(u, i.site)
}

// Secrets rend les valeurs de l'identifiant id, après vérification du
// droit de u, clés = agentproto.ChampUser, ChampPass, ChampEnable,
// ChampCleSSH, ChampSNMP (absentes si vides). Journalise
// journal.credential_used, sans aucune valeur. Réservé au lancement d'une
// exécution (internal/executions).
func Secrets(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (map[string]string, error) {
	i, err := lire(ctx, d, id)
	if err != nil {
		return nil, err
	}
	if !visible(u, i) {
		return nil, ErrRefuse
	}
	s, err := ouvrir(ctx, d, id)
	if err != nil {
		return nil, err
	}
	ecrireJournal(ctx, d, u, i, "journal.credential_used")
	return s, nil
}

// ouvrir rend les valeurs descellées de l'identifiant id, sans contrôle
// ni journal (Secrets, SecretsSysteme).
func ouvrir(ctx context.Context, d *app.Deps, id int64) (map[string]string, error) {
	cols := make([]string, len(champs))
	for k, c := range champs {
		cols[k] = c.Colonne
	}
	brut := make([][]byte, len(champs))
	dest := make([]any, len(champs))
	for k := range brut {
		dest[k] = &brut[k]
	}
	if err := d.DB.QueryRowContext(ctx, `SELECT `+strings.Join(cols, ", ")+` FROM identifiants WHERE id = ?`, id).Scan(dest...); err != nil {
		return nil, err
	}
	s := map[string]string{}
	for k, c := range champs {
		if len(brut[k]) == 0 {
			continue
		}
		clair, err := d.Cles.Ouvrir(brut[k])
		if err != nil {
			return nil, fmt.Errorf("identifiants: %d, %s illisible", id, c.Colonne) // jamais la valeur
		}
		s[c.Cle] = string(clair)
	}
	return s, nil
}

// ecrireJournal note l'action sur i : son nom seulement, jamais une valeur.
func ecrireJournal(ctx context.Context, d *app.Deps, u *app.Utilisateur, i Identifiant, action string) {
	var boitier *int64
	if i.BoitierID != 0 {
		boitier = &i.BoitierID
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, boitier, action, i.Nom); err != nil {
		log.Printf("identifiants: journal : %v", err)
	}
}
