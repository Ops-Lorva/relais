// Package groupes tient les groupes de sites (migration 740) : un groupe
// réunit des sites ; accordé à un compte, il lui ouvre ses sites (vue
// sites_ouverts), y compris ceux qu'on y ajoute ensuite ; une publication
// de script peut le viser (publication.Cible.Groupes). Rien ne se
// supprime : archiver un groupe, en sortir un site ou retirer un accord
// pose retire_le. Seuls les admins écrivent ; chaque écriture est
// journalisée. Tout retrait publie utilisateur.droits pour chaque compte
// qui perd un site (internal/acces ferme ses terminaux et rebonds) ; un
// changement d'un groupe visé par une publication renvoie leur liste aux
// boîtiers, regroupé sur une seconde.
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
	// ErrRefuse : réservé aux admins.
	ErrRefuse = errors.New("groupes: réservé aux admins")
	// ErrIntrouvable : groupe inconnu ou archivé.
	ErrIntrouvable = errors.New("groupes: groupe introuvable")
	// ErrNom : nom vide, trop long (80 caractères) ou porteur d'un
	// caractère de contrôle.
	ErrNom = errors.New("groupes: nom invalide")
	// ErrSite : site inconnu.
	ErrSite = errors.New("groupes: site inconnu")
	// ErrCompte : compte inconnu.
	ErrCompte = errors.New("groupes: compte inconnu")
)

// longueurMax borne le nom d'un groupe, en caractères.
const longueurMax = 80

// Groupe est un groupe en cours, avec le nombre de ses sites et des comptes
// à qui il est accordé.
type Groupe struct {
	ID             int64
	Nom            string
	Sites, Comptes int
}

// nettoyerNom ôte les espaces de bord et contrôle le nom.
func nettoyerNom(nom string) (string, error) {
	nom = strings.TrimSpace(nom)
	if nom == "" || utf8.RuneCountInString(nom) > longueurMax || strings.ContainsFunc(nom, unicode.IsControl) || !utf8.ValidString(nom) {
		return "", ErrNom
	}
	return nom, nil
}

// admin refuse tout compte sans le droit sites.gerer.
func admin(u *app.Utilisateur) error {
	if !u.Peut(droits.SitesGerer) {
		return ErrRefuse
	}
	return nil
}

// enCours rend le nom du groupe id s'il est en cours, ErrIntrouvable sinon.
func enCours(ctx context.Context, d *app.Deps, id int64) (string, error) {
	var nom string
	err := d.DB.QueryRowContext(ctx, `SELECT nom FROM groupes_en_cours WHERE id = ?`, id).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrIntrouvable
	}
	return nom, err
}

// Creer crée le groupe nom et rend son id.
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

// Renommer renomme le groupe en cours id.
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

// Archiver archive le groupe id (« Supprimer le groupe ») : ses sites et
// ses accords ne comptent plus, ses lignes restent.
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

// AjouterSites met les sites dans le groupe id ; un site déjà dedans est
// laissé tel quel. Tout ou rien.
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

// RetirerSite sort le site du groupe id.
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

// Accorder accorde le groupe en cours groupe au compte utilisateurID.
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

// RetirerAccord retire le groupe au compte utilisateurID.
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

// retrait applique ecrire (un retrait du groupe id), le journalise, puis
// publie utilisateur.droits pour chaque compte qui y perd un site et
// renvoie les listes de scripts si une publication vise le groupe.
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
			// Interne : internal/acces ferme ce que le compte ne voit plus.
			d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, Quand: time.Now(), SujetID: &c,
				ActeurID: &u.ID, Acteur: u.Nom})
		}
	}
	pousserSiPublie(ctx, d, id)
	return nil
}

// ouverts rend les sites que voit chaque compte (sites_visibles : sites
// ouverts et site par défaut).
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

// ids rend la première colonne entière des lignes de q.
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

// Lister rend les groupes en cours, par nom.
func Lister(ctx context.Context, d *app.Deps) ([]Groupe, error) {
	return lister(ctx, d, ``)
}

// GroupesDeSite rend les groupes en cours qui contiennent le site.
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

// SitesDe rend les sites du groupe en cours, par id.
func SitesDe(ctx context.Context, d *app.Deps, groupe int64) ([]int64, error) {
	return ids(ctx, d, `SELECT site_id FROM groupe_sites_en_cours WHERE groupe_id = ? ORDER BY site_id`, groupe)
}

// ComptesDuGroupe rend les comptes à qui le groupe en cours est accordé,
// par id.
func ComptesDuGroupe(ctx context.Context, d *app.Deps, groupe int64) ([]int64, error) {
	return ids(ctx, d, `SELECT utilisateur_id FROM utilisateur_groupes_en_cours WHERE groupe_id = ? ORDER BY utilisateur_id`, groupe)
}

// Couverts rend le nombre de sites distincts couverts par des sites directs
// et des groupes (en cours).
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

// ecrireJournal note l'action, nom du groupe en détail.
func ecrireJournal(ctx context.Context, d *app.Deps, u *app.Utilisateur, action, detail string) {
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, detail); err != nil {
		log.Printf("groupes: journal : %v", err)
	}
}

// delaiPousser regroupe les renvois de listes de changements en série.
var delaiPousser = time.Second

// enAttente tient, par Deps, un renvoi de listes déjà prévu.
var enAttente = struct {
	sync.Mutex
	m map[*app.Deps]bool
}{m: map[*app.Deps]bool{}}

// pousserSiPublie prévoit un renvoi des listes de scripts si une
// publication en cours vise le groupe id ; un seul renvoi par délai.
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
