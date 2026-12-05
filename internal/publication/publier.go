package publication

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// ErrCible : sélection vide, ou site, boîtier ou groupe inconnu (groupe
// archivé compris).
var ErrCible = errors.New("publication: cible invalide")

// cibleTous est la cible « tout le parc ».
const cibleTous = "tous"

// Cible est la destination d'une publication : tout le parc, ou des
// sites, des boîtiers et des groupes de sites choisis. Un groupe se résout
// à chaque calcul de liste : un site ajouté au groupe est couvert d'office.
// Sans groupe, la colonne s'écrit comme en 0.6.
type Cible struct {
	Tous     bool    `json:"-"`
	Sites    []int64 `json:"sites"`
	Boitiers []int64 `json:"boitiers"`
	Groupes  []int64 `json:"groupes,omitempty"`
}

// encoder rend la colonne publications.cible.
func (c Cible) encoder() string {
	if c.Tous {
		return cibleTous
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// lireCible relit publications.cible ; illisible, la cible est vide.
func lireCible(s string) Cible {
	if s == cibleTous {
		return Cible{Tous: true}
	}
	var c Cible
	json.Unmarshal([]byte(s), &c)
	return c
}

// contient dit si la cible atteint le boîtier du site donné, membre des
// groupes en cours groupes.
func (c Cible) contient(boitierID int64, siteID *int64, groupes []int64) bool {
	return c.Tous || slices.Contains(c.Boitiers, boitierID) || siteID != nil && slices.Contains(c.Sites, *siteID) ||
		slices.ContainsFunc(c.Groupes, func(g int64) bool { return slices.Contains(groupes, g) })
}

// verifierCible contrôle que la sélection n'est pas vide et que ses sites,
// boîtiers (non révoqués) et groupes (en cours) existent.
func verifierCible(ctx context.Context, d *app.Deps, c *Cible) error {
	if c.Tous {
		c.Sites, c.Boitiers, c.Groupes = nil, nil, nil
		return nil
	}
	for _, l := range []*[]int64{&c.Sites, &c.Boitiers, &c.Groupes} {
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
	if len(c.Sites)+len(c.Boitiers)+len(c.Groupes) == 0 {
		return ErrCible
	}
	for _, v := range []struct {
		q   string
		ids []int64
	}{
		{`SELECT COUNT(*) FROM sites WHERE id = ?`, c.Sites},
		{`SELECT COUNT(*) FROM boitiers WHERE id = ? AND revoque_le IS NULL`, c.Boitiers},
		{`SELECT COUNT(*) FROM groupes_en_cours WHERE id = ?`, c.Groupes},
	} {
		for _, id := range v.ids {
			var n int
			if err := d.DB.QueryRowContext(ctx, v.q, id).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return ErrCible
			}
		}
	}
	return nil
}

// signerEtPublier signe le script id avec la clé active (par le hub, ou
// signature collée) puis le publie vers c. Rien n'est publié si la
// signature échoue.
func signerEtPublier(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, phrase, collee string, c Cible) (int64, error) {
	if err := verifierCible(ctx, d, &c); err != nil {
		return 0, err
	}
	if err := signer(ctx, d, u, id, phrase, collee); err != nil {
		return 0, err
	}
	s, err := lireScript(ctx, d, id)
	if err != nil {
		return 0, err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO publications (script_id, cible, publie_par, publie_le) VALUES (?, ?, ?, ?)`,
		id, c.encoder(), u.ID, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	pub, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE scripts SET etat = 'publie' WHERE id = ?`, id); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	journaliser(ctx, d, u, nil, "publication.audit.published", s.Slug+" "+s.Version+" · "+c.encoder())
	Pousser(ctx, d)
	return pub, nil
}

// retirer retire la publication pub du script id ; le script repasse en
// brouillon s'il n'est plus publié nulle part.
func retirer(ctx context.Context, d *app.Deps, u *app.Utilisateur, id, pub int64) error {
	var slug, version, cible string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(s.slug, ''), IFNULL(s.version, ''), p.cible FROM publications p JOIN scripts s ON s.id = p.script_id
		WHERE p.id = ? AND p.script_id = ? AND p.retire_le IS NULL`, pub, id).Scan(&slug, &version, &cible)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIntrouvable
	}
	if err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE publications SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), pub); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE scripts SET etat = 'brouillon' WHERE id = ? AND etat = 'publie'
		AND NOT EXISTS (SELECT 1 FROM publications WHERE script_id = ? AND retire_le IS NULL)`, id, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	journaliser(ctx, d, u, nil, "publication.audit.withdrawn", slug+" "+version+" · "+cible)
	Pousser(ctx, d)
	return nil
}

// PublicationVue est une publication en cours, telle qu'affichée.
type PublicationVue struct {
	ID     int64
	Tous   bool
	Cibles []string // noms des sites, boîtiers et groupes choisis
	Par    string
	Le     int64
}

// EtatScript dit, pour la fiche d'un script, sa dernière signature, ses
// publications en cours et les boîtiers qui l'ont refusé.
type EtatScript struct {
	Signe        bool
	CleID        string
	HorsLigne    bool
	SignePar     string
	SigneLe      int64
	Publications []PublicationVue
	Refuse       []string // noms des boîtiers
}

// Etat rend l'état de signature et de publication du script id.
func Etat(ctx context.Context, d *app.Deps, id int64) (EtatScript, error) {
	var e EtatScript
	err := d.DB.QueryRowContext(ctx, `SELECT g.cle_id, g.hors_ligne, IFNULL(u.nom, ''), IFNULL(g.signe_le, 0)
		FROM signatures g LEFT JOIN utilisateurs u ON u.id = g.signe_par
		WHERE g.type = 'script' AND g.objet_id = ? ORDER BY g.id DESC LIMIT 1`, id).Scan(&e.CleID, &e.HorsLigne, &e.SignePar, &e.SigneLe)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return e, err
	}
	e.Signe = err == nil
	noms := map[string]map[int64]string{"sites": {}, "boitiers": {}, "groupes_sites": {}}
	for table, m := range noms {
		rows, err := d.DB.QueryContext(ctx, `SELECT id, IFNULL(nom, '') FROM `+table)
		if err != nil {
			return e, err
		}
		for rows.Next() {
			var i int64
			var n string
			if rows.Scan(&i, &n) == nil {
				m[i] = n
			}
		}
		rows.Close()
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT p.id, p.cible, IFNULL(u.nom, ''), IFNULL(p.publie_le, 0)
		FROM publications p LEFT JOIN utilisateurs u ON u.id = p.publie_par
		WHERE p.script_id = ? AND p.retire_le IS NULL ORDER BY p.id`, id)
	if err != nil {
		return e, err
	}
	defer rows.Close()
	for rows.Next() {
		var p PublicationVue
		var cible string
		if err := rows.Scan(&p.ID, &cible, &p.Par, &p.Le); err != nil {
			return e, err
		}
		c := lireCible(cible)
		p.Tous = c.Tous
		for _, s := range c.Sites {
			p.Cibles = append(p.Cibles, nomOuID(noms["sites"], s))
		}
		for _, b := range c.Boitiers {
			p.Cibles = append(p.Cibles, nomOuID(noms["boitiers"], b))
		}
		for _, g := range c.Groupes {
			p.Cibles = append(p.Cibles, nomOuID(noms["groupes_sites"], g))
		}
		e.Publications = append(e.Publications, p)
	}
	if err := rows.Err(); err != nil {
		return e, err
	}
	rows.Close()
	var slug, version string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(slug, ''), IFNULL(version, '') FROM scripts WHERE id = ?`, id).Scan(&slug, &version); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return e, ErrIntrouvable
		}
		return e, err
	}
	rows, err = d.DB.QueryContext(ctx, `SELECT b.nom FROM boitiers b, json_each(b.scripts_refuses) r
		WHERE b.revoque_le IS NULL AND r.value = ? ORDER BY b.nom`, slug+"@"+version)
	if err != nil {
		return e, err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			e.Refuse = append(e.Refuse, n)
		}
	}
	return e, rows.Err()
}

func nomOuID(m map[int64]string, id int64) string {
	if n := strings.TrimSpace(m[id]); n != "" {
		return n
	}
	return "#" + strconv.FormatInt(id, 10)
}
