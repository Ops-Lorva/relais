package profils

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Storage errors.
var (
	ErrIntrouvable = errors.New("profils: profil introuvable")
	ErrNomPris     = errors.New("profils: nom déjà pris")
)

// Ligne is a current profile (neither replaced nor removed): a site's
// template or a box's profile.
type Ligne struct {
	ID        int64
	SiteID    *int64
	BoitierID *int64
	Profil    agentproto.Profil
	Origine   string // hub | boitier
	CreeLe    int64
}

// Modele says whether the row is a site template.
func (l Ligne) Modele() bool { return l.SiteID != nil }

// Cible designates a profile's owner: a site (template) or a box, never
// both.
type Cible struct {
	SiteID, BoitierID *int64
}

// Acteur is the author of a modification, for the log.
type Acteur struct {
	ID  *int64 // nil: the box
	Nom string
}

const colonnes = `id, site_id, boitier_id, contenu, version, origine, IFNULL(cree_le, 0)`

func scanner(sc interface{ Scan(...any) error }) (Ligne, error) {
	var l Ligne
	var site, boitier sql.NullInt64
	var contenu string
	var version int64
	if err := sc.Scan(&l.ID, &site, &boitier, &contenu, &version, &l.Origine, &l.CreeLe); err != nil {
		return l, err
	}
	if site.Valid {
		l.SiteID = &site.Int64
	}
	if boitier.Valid {
		l.BoitierID = &boitier.Int64
	}
	if err := json.Unmarshal([]byte(contenu), &l.Profil); err != nil {
		return l, fmt.Errorf("profil %d illisible : %w", l.ID, err)
	}
	l.Profil.Version = version
	return l, nil
}

func lignes(ctx context.Context, db *sql.DB, filtre string, args ...any) ([]Ligne, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+colonnes+` FROM profils_reseau
		WHERE remplace_le IS NULL AND retire_le IS NULL AND `+filtre+` ORDER BY nom COLLATE NOCASE, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ls []Ligne
	for rows.Next() {
		l, err := scanner(rows)
		if err != nil {
			return nil, err
		}
		ls = append(ls, l)
	}
	return ls, rows.Err()
}

// ModelesDuSite returns a site's current templates, by name.
func ModelesDuSite(ctx context.Context, d *app.Deps, siteID int64) ([]Ligne, error) {
	return lignes(ctx, d.DB, `site_id = ?`, siteID)
}

// ProfilsDuBoitier returns the box's own profiles, by name.
func ProfilsDuBoitier(ctx context.Context, d *app.Deps, boitierID int64) ([]Ligne, error) {
	return lignes(ctx, d.DB, `boitier_id = ?`, boitierID)
}

// Lire returns the current profile of the given ID.
func Lire(ctx context.Context, d *app.Deps, id int64) (Ligne, error) {
	l, err := scanner(d.DB.QueryRowContext(ctx, `SELECT `+colonnes+` FROM profils_reseau
		WHERE id = ? AND remplace_le IS NULL AND retire_le IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrIntrouvable
	}
	return l, err
}

// LigneBoitier is a box's own profile, with the box's name.
type LigneBoitier struct {
	Ligne
	Appareil int64 // box identifier
	Boitier  string
}

// ProfilsDesBoitiersDuSite returns the profiles specific to the site's boxes, by box
// then by name.
func ProfilsDesBoitiersDuSite(ctx context.Context, d *app.Deps, siteID int64) ([]LigneBoitier, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom COLLATE NOCASE, id`, siteID)
	if err != nil {
		return nil, err
	}
	type boitier struct {
		id  int64
		nom string
	}
	var bs []boitier
	for rows.Next() {
		var b boitier
		if err := rows.Scan(&b.id, &b.nom); err != nil {
			rows.Close()
			return nil, err
		}
		bs = append(bs, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var l []LigneBoitier
	for _, b := range bs {
		ls, err := ProfilsDuBoitier(ctx, d, b.id)
		if err != nil {
			return nil, err
		}
		for _, x := range ls {
			l = append(l, LigneBoitier{Ligne: x, Appareil: b.id, Boitier: b.nom})
		}
	}
	return l, nil
}

// PasserAuSite makes profile id, specific to a box of the site, a profile of the
// site: all its boxes receive it, this one keeps it under the same name.
// ErrNomPris if the site already has a profile with this name,
// ErrIntrouvable if the profile is not that of a box of this site.
func PasserAuSite(ctx context.Context, d *app.Deps, a Acteur, siteID, id int64) error {
	l, err := Lire(ctx, d, id)
	if err != nil {
		return err
	}
	if l.BoitierID == nil {
		return ErrIntrouvable
	}
	maintenant := time.Now().Unix()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var duSite bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM boitiers WHERE id = ? AND site_id = ? AND revoque_le IS NULL)`,
		*l.BoitierID, siteID).Scan(&duSite); err != nil {
		return err
	}
	if !duSite {
		return ErrIntrouvable
	}
	var pris int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profils_reseau WHERE nom = ? COLLATE NOCASE AND site_id = ?
		AND remplace_le IS NULL AND retire_le IS NULL`, l.Profil.Nom, siteID).Scan(&pris); err != nil {
		return err
	}
	if pris > 0 {
		return ErrNomPris
	}
	p := l.Profil
	p.Version = 1
	contenu, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO profils_reseau (site_id, nom, contenu, version, origine, cree_par, cree_le)
		VALUES (?, ?, ?, 1, 'hub', ?, ?)`, siteID, p.Nom, string(contenu), a.ID, maintenant); err != nil {
		return err
	}
	// The box's profile gives way to the site's; never deleted.
	if _, err := tx.ExecContext(ctx, `UPDATE profils_reseau SET remplace_le = ? WHERE id = ? AND remplace_le IS NULL AND retire_le IS NULL`, maintenant, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := journal.Ecrire(ctx, d.DB, a.ID, a.Nom, l.BoitierID, "profiles.audit.moved_to_site", p.Nom); err != nil {
		return err
	}
	pousser(ctx, d, Cible{SiteID: &siteID})
	return nil
}

// Liste returns the profiles sent to the box: the templates of its
// current site and its own profiles; an own profile replaces the template
// with the same name. prevu is the profile planned for the first boot.
func Liste(ctx context.Context, d *app.Deps, boitierID int64) (liste []Ligne, prevu string, err error) {
	var site sql.NullInt64
	var p sql.NullString
	err = d.DB.QueryRowContext(ctx, `SELECT site_id, profil_prevu FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&site, &p)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrIntrouvable
	}
	if err != nil {
		return nil, "", err
	}
	propres, err := ProfilsDuBoitier(ctx, d, boitierID)
	if err != nil {
		return nil, "", err
	}
	liste = propres
	if site.Valid {
		modeles, err := ModelesDuSite(ctx, d, site.Int64)
		if err != nil {
			return nil, "", err
		}
		for _, m := range modeles {
			if !slices.ContainsFunc(propres, func(l Ligne) bool { return l.Profil.Nom == m.Profil.Nom }) {
				liste = append(liste, m)
			}
		}
	}
	slices.SortFunc(liste, func(a, b Ligne) int { return cmp.Compare(a.Profil.Nom, b.Profil.Nom) })
	return liste, p.String, nil
}

// Enregistrer creates (ancien = 0) or modifies the target's profile: a
// modification creates a new version, the old one keeps remplace_le.
func Enregistrer(ctx context.Context, d *app.Deps, a Acteur, c Cible, ancien int64, p agentproto.Profil, origine string) (Ligne, error) {
	if err := Valider(p); err != nil {
		return Ligne{}, err
	}
	maintenant := time.Now().Unix()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return Ligne{}, err
	}
	defer tx.Rollback()
	version := int64(1)
	if ancien != 0 {
		var site, boitier sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT site_id, boitier_id, version FROM profils_reseau
			WHERE id = ? AND remplace_le IS NULL AND retire_le IS NULL`, ancien).Scan(&site, &boitier, &version)
		if errors.Is(err, sql.ErrNoRows) || !memeCible(c, site, boitier) {
			return Ligne{}, ErrIntrouvable
		}
		if err != nil {
			return Ligne{}, err
		}
		version++
		if _, err := tx.ExecContext(ctx, `UPDATE profils_reseau SET remplace_le = ? WHERE id = ?`, maintenant, ancien); err != nil {
			return Ligne{}, err
		}
	}
	var pris int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profils_reseau WHERE nom = ? AND remplace_le IS NULL AND retire_le IS NULL
		AND site_id IS ? AND boitier_id IS ?`, p.Nom, c.SiteID, c.BoitierID).Scan(&pris); err != nil {
		return Ligne{}, err
	}
	if pris > 0 {
		return Ligne{}, ErrNomPris
	}
	p.Version = version
	contenu, err := json.Marshal(p)
	if err != nil {
		return Ligne{}, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO profils_reseau (site_id, boitier_id, nom, contenu, version, origine, cree_par, cree_le)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, c.SiteID, c.BoitierID, p.Nom, string(contenu), version, origine, a.ID, maintenant)
	if err != nil {
		return Ligne{}, err
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return Ligne{}, err
	}
	action := "profiles.audit.saved"
	if c.SiteID != nil {
		action = "profiles.audit.template_saved"
	}
	if err := journal.Ecrire(ctx, d.DB, a.ID, a.Nom, c.BoitierID, action, fmt.Sprintf("%s · v%d", p.Nom, version)); err != nil {
		return Ligne{}, err
	}
	pousser(ctx, d, c)
	return Ligne{ID: id, SiteID: c.SiteID, BoitierID: c.BoitierID, Profil: p, Origine: origine, CreeLe: maintenant}, nil
}

func memeCible(c Cible, site, boitier sql.NullInt64) bool {
	if c.SiteID != nil {
		return site.Valid && site.Int64 == *c.SiteID
	}
	return c.BoitierID != nil && boitier.Valid && boitier.Int64 == *c.BoitierID
}

// Retirer removes the target's current profile id (retire_le); it is
// never deleted.
func Retirer(ctx context.Context, d *app.Deps, a Acteur, c Cible, id int64) error {
	l, err := Lire(ctx, d, id)
	if err != nil {
		return err
	}
	var site, boitier sql.NullInt64
	if l.SiteID != nil {
		site = sql.NullInt64{Int64: *l.SiteID, Valid: true}
	}
	if l.BoitierID != nil {
		boitier = sql.NullInt64{Int64: *l.BoitierID, Valid: true}
	}
	if !memeCible(c, site, boitier) {
		return ErrIntrouvable
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE profils_reseau SET retire_le = ? WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), id); err != nil {
		return err
	}
	if err := journal.Ecrire(ctx, d.DB, a.ID, a.Nom, c.BoitierID, "profiles.audit.retired", l.Profil.Nom); err != nil {
		return err
	}
	pousser(ctx, d, c)
	return nil
}
