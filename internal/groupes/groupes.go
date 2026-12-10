// Package groupes holds the site groups (migration 740): a group gathers
// sites; granted to an account, it opens its sites to it (sites_ouverts
// view), including those added to it later; a script publication can
// target it (publication.Cible.Groupes). Nothing is deleted: archiving a
// group, taking a site out of it or removing a grant sets retire_le. Only
// admins write; each write is logged. Any removal publishes
// utilisateur.droits for each account that loses a site (internal/acces
// closes its terminals and jumps); a change of a group targeted by a
// publication sends their list again to the boxes, grouped over one
// second.
package groupes

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/publication"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var (
	// ErrRefuse: reserved for admins.
	ErrRefuse = errors.New("groupes: réservé aux admins")
	// ErrIntrouvable: unknown or archived group.
	ErrIntrouvable = errors.New("groupes: groupe introuvable")
	// ErrNom: empty name, too long (80 characters) or carrying a control
	// character.
	ErrNom = errors.New("groupes: nom invalide")
	// ErrSite: unknown site.
	ErrSite = errors.New("groupes: site inconnu")
	// ErrCompte: unknown account.
	ErrCompte = errors.New("groupes: compte inconnu")
)

// longueurMax bounds a group's name, in characters.
const longueurMax = 80

// Groupe is a current group, with the number of its sites and of the
// accounts it is granted to.
type Groupe struct {
	ID             int64
	Nom            string
	Sites, Comptes int
}

// nettoyerNom trims the edge spaces and checks the name.
func nettoyerNom(nom string) (string, error) {
	nom = strings.TrimSpace(nom)
	if nom == "" || utf8.RuneCountInString(nom) > longueurMax || strings.ContainsFunc(nom, unicode.IsControl) || !utf8.ValidString(nom) {
		return "", ErrNom
	}
	return nom, nil
}

// admin refuses any account without the sites.gerer right.
func admin(u *app.Utilisateur) error {
	if !u.Peut(droits.SitesGerer) {
		return ErrRefuse
	}
	return nil
}

// enCours returns the name of group id if it is current, ErrIntrouvable
// otherwise.
func enCours(ctx context.Context, d *app.Deps, id int64) (string, error) {
	var nom string
	err := d.DB.QueryRowContext(ctx, `SELECT nom FROM groupes_en_cours WHERE id = ?`, id).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrIntrouvable
	}
	return nom, err
}

// Creer creates group nom and returns its id.
func Creer(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom string) (int64, error) {
	if err := admin(u); err != nil {
		return 0, err
	}
	nom, err := nettoyerNom(nom)
	if err != nil {
		return 0, err
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO groupes_sites (nom, cree_le) VALUES (?, ?)`, nom, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err == nil {
		ecrireJournal(ctx, d, u, "journal.group_created", nom)
	}
	return id, err
}

// Renommer renames current group id.
func Renommer(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, nom string) error {
	if err := admin(u); err != nil {
		return err
	}
	nom, err := nettoyerNom(nom)
	if err != nil {
		return err
	}
	ancien, err := enCours(ctx, d, id)
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE groupes_sites SET nom = ? WHERE id = ? AND retire_le IS NULL`, nom, id); err != nil {
		return err
	}
	ecrireJournal(ctx, d, u, "journal.group_renamed", ancien+" → "+nom)
	return nil
}

// Archiver archives group id ("Supprimer le groupe"): its sites and its
// grants no longer count, its rows stay.
func Archiver(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	if err := admin(u); err != nil {
		return err
	}
	nom, err := enCours(ctx, d, id)
	if err != nil {
		return err
	}
	return retrait(ctx, d, u, id, func() error {
		_, err := d.DB.ExecContext(ctx, `UPDATE groupes_sites SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), id)
		return err
	}, "journal.group_archived", nom)
}

// AjouterSites puts the sites into group id; a site already in it is
// left as is. All or nothing.
func AjouterSites(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, sites []int64) error {
	if err := admin(u); err != nil {
		return err
	}
	nom, err := enCours(ctx, d, id)
	if err != nil {
		return err
	}
	sites = slices.Clone(sites)
	slices.Sort(sites)
	sites = slices.Compact(sites)
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ajoutes []string
	for _, s := range sites {
		var site string
		err := tx.QueryRowContext(ctx, `SELECT nom FROM sites WHERE id = ?`, s).Scan(&site)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSite
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le)
			SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM groupe_sites WHERE groupe_id = ? AND site_id = ? AND retire_le IS NULL)`,
			id, s, time.Now().Unix(), id, s)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			ajoutes = append(ajoutes, site)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(ajoutes) > 0 {
		ecrireJournal(ctx, d, u, "journal.group_sites_added", nom+" · "+strings.Join(ajoutes, ", "))
		pousserSiPublie(ctx, d, id)
	}
	return nil
}

// RetirerSite takes the site out of group id.
func RetirerSite(ctx context.Context, d *app.Deps, u *app.Utilisateur, id, site int64) error {
	if err := admin(u); err != nil {
		return err
	}
	nom, err := enCours(ctx, d, id)
	if err != nil {
		return err
	}
	var nomSite string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL((SELECT nom FROM sites WHERE id = ?), '')`, site).Scan(&nomSite); err != nil {
		return err
	}
	return retrait(ctx, d, u, id, func() error {
		_, err := d.DB.ExecContext(ctx, `UPDATE groupe_sites SET retire_le = ? WHERE groupe_id = ? AND site_id = ? AND retire_le IS NULL`,
			time.Now().Unix(), id, site)
		return err
	}, "journal.group_site_removed", nom+" · "+nomSite)
}

// Accorder grants current group groupe to account utilisateurID.
func Accorder(ctx context.Context, d *app.Deps, u *app.Utilisateur, utilisateurID, groupe int64) error {
	if err := admin(u); err != nil {
		return err
	}
	nom, err := enCours(ctx, d, groupe)
	if err != nil {
		return err
	}
	compte, err := nomCompte(ctx, d, utilisateurID)
	if err != nil {
		return err
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le)
		SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM utilisateur_groupes WHERE utilisateur_id = ? AND groupe_id = ? AND retire_le IS NULL)`,
		utilisateurID, groupe, time.Now().Unix(), utilisateurID, groupe)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		ecrireJournal(ctx, d, u, "journal.group_granted", nom+" · "+compte)
	}
	return nil
}

// RetirerAccord removes the group from account utilisateurID.
func RetirerAccord(ctx context.Context, d *app.Deps, u *app.Utilisateur, utilisateurID, groupe int64) error {
	if err := admin(u); err != nil {
		return err
	}
	nom, err := enCours(ctx, d, groupe)
	if err != nil {
		return err
	}
	compte, err := nomCompte(ctx, d, utilisateurID)
	if err != nil {
		return err
	}
	return retrait(ctx, d, u, groupe, func() error {
		_, err := d.DB.ExecContext(ctx, `UPDATE utilisateur_groupes SET retire_le = ? WHERE utilisateur_id = ? AND groupe_id = ? AND retire_le IS NULL`,
			time.Now().Unix(), utilisateurID, groupe)
		return err
	}, "journal.group_revoked", nom+" · "+compte)
}

func nomCompte(ctx context.Context, d *app.Deps, id int64) (string, error) {
	var nom string
	err := d.DB.QueryRowContext(ctx, `SELECT nom FROM utilisateurs WHERE id = ?`, id).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCompte
	}
	return nom, err
}

// retrait applies ecrire (a removal from group id), logs it, then
// publishes utilisateur.droits for each account that loses a site through
// it and sends the script lists again if a publication targets the
// group.
func retrait(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, ecrire func() error, action, detail string) error {
	comptes, err := ComptesDuGroupe(ctx, d, id)
	if err != nil {
		return err
	}
	avant, err := ouverts(ctx, d, comptes)
	if err != nil {
		return err
	}
	if err := ecrire(); err != nil {
		return err
	}
	ecrireJournal(ctx, d, u, action, detail)
	apres, err := ouverts(ctx, d, comptes)
	if err != nil {
		return err
	}
	for _, c := range comptes {
		if slices.ContainsFunc(avant[c], func(s int64) bool { return !slices.Contains(apres[c], s) }) {
			// Internal: internal/acces closes what the account no longer sees.
			d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, Quand: time.Now(), SujetID: &c,
				ActeurID: &u.ID, Acteur: u.Nom})
		}
	}
	pousserSiPublie(ctx, d, id)
	return nil
}

// ouverts returns the sites each account sees (sites_visibles: open sites
// and default site).
func ouverts(ctx context.Context, d *app.Deps, comptes []int64) (map[int64][]int64, error) {
	m := map[int64][]int64{}
	for _, c := range comptes {
		l, err := ids(ctx, d, `SELECT DISTINCT site_id FROM sites_visibles WHERE utilisateur_id = ? ORDER BY site_id`, c)
		if err != nil {
			return nil, err
		}
		m[c] = l
	}
	return m, nil
}

// ids returns the first integer column of q's rows.
func ids(ctx context.Context, d *app.Deps, q string, args ...any) ([]int64, error) {
	rows, err := d.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []int64
	for rows.Next() {
		var i int64
		if err := rows.Scan(&i); err != nil {
			return nil, err
		}
		l = append(l, i)
	}
	return l, rows.Err()
}

// Lister returns the current groups, by name.
func Lister(ctx context.Context, d *app.Deps) ([]Groupe, error) {
	return lister(ctx, d, ``)
}

// GroupesDeSite returns the current groups that contain the site.
func GroupesDeSite(ctx context.Context, d *app.Deps, site int64) ([]Groupe, error) {
	return lister(ctx, d, ` WHERE g.id IN (SELECT groupe_id FROM groupe_sites_en_cours WHERE site_id = ?)`, site)
}

func lister(ctx context.Context, d *app.Deps, filtre string, args ...any) ([]Groupe, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT g.id, g.nom,
		(SELECT COUNT(*) FROM groupe_sites_en_cours s WHERE s.groupe_id = g.id),
		(SELECT COUNT(*) FROM utilisateur_groupes_en_cours c WHERE c.groupe_id = g.id)
		FROM groupes_en_cours g`+filtre+` ORDER BY g.nom COLLATE NOCASE, g.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Groupe
	for rows.Next() {
		var g Groupe
		if err := rows.Scan(&g.ID, &g.Nom, &g.Sites, &g.Comptes); err != nil {
			return nil, err
		}
		l = append(l, g)
	}
	return l, rows.Err()
}

// SitesDe returns the sites of the current group, by id.
func SitesDe(ctx context.Context, d *app.Deps, groupe int64) ([]int64, error) {
	return ids(ctx, d, `SELECT site_id FROM groupe_sites_en_cours WHERE groupe_id = ? ORDER BY site_id`, groupe)
}

// ComptesDuGroupe returns the accounts the current group is granted to,
// by id.
func ComptesDuGroupe(ctx context.Context, d *app.Deps, groupe int64) ([]int64, error) {
	return ids(ctx, d, `SELECT utilisateur_id FROM utilisateur_groupes_en_cours WHERE groupe_id = ? ORDER BY utilisateur_id`, groupe)
}

// Couverts returns the number of distinct sites covered by direct sites
// and (current) groups.
func Couverts(ctx context.Context, d *app.Deps, sitesDirects, groupes []int64) (int, error) {
	vus := map[int64]bool{}
	for _, s := range sitesDirects {
		vus[s] = true
	}
	for _, g := range groupes {
		l, err := SitesDe(ctx, d, g)
		if err != nil {
			return 0, err
		}
		for _, s := range l {
			vus[s] = true
		}
	}
	return len(vus), nil
}

// ecrireJournal records the action, group name as detail.
func ecrireJournal(ctx context.Context, d *app.Deps, u *app.Utilisateur, action, detail string) {
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, detail); err != nil {
		log.Printf("groupes: journal : %v", err)
	}
}

// delaiPousser groups the list resends of changes in a row.
var delaiPousser = time.Second

// enAttente holds, per Deps, a list resend already scheduled.
var enAttente = struct {
	sync.Mutex
	m map[*app.Deps]bool
}{m: map[*app.Deps]bool{}}

// pousserSiPublie schedules a resend of the script lists if a current
// publication targets group id; a single resend per delay.
func pousserSiPublie(ctx context.Context, d *app.Deps, id int64) {
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM publications p,
		json_each(CASE WHEN json_valid(p.cible) THEN p.cible ELSE '{}' END, '$.groupes') g
		WHERE p.retire_le IS NULL AND g.value = ?`, id).Scan(&n); err != nil {
		log.Printf("groupes: publications du groupe %d : %v", id, err)
		return
	}
	if n == 0 {
		return
	}
	enAttente.Lock()
	defer enAttente.Unlock()
	if enAttente.m[d] {
		return
	}
	enAttente.m[d] = true
	time.AfterFunc(delaiPousser, func() {
		enAttente.Lock()
		delete(enAttente.m, d)
		enAttente.Unlock()
		publication.Pousser(context.Background(), d)
	})
}
