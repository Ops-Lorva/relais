package notifications

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// Abonnement is a user's choice for an event type.
type Abonnement struct {
	Type        evenements.Type
	Actif       bool
	Obligatoire bool // compte.securite: always checked
}

// permis says whether a user of this role can receive the event.
func permis(def evenements.Definition, admin bool) bool {
	return def.Audience&(evenements.AudienceSite|evenements.AudienceCompte) != 0 ||
		def.Audience&evenements.AudienceAdmin != 0 && admin
}

// choix returns the user's recorded subscriptions.
func choix(ctx context.Context, d *app.Deps, utilisateurID int64) (map[evenements.Type]bool, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT evenement, actif FROM abonnements WHERE utilisateur_id = ?`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[evenements.Type]bool{}
	for rows.Next() {
		var t string
		var actif bool
		if err := rows.Scan(&t, &actif); err != nil {
			return nil, err
		}
		m[evenements.Type(t)] = actif
	}
	return m, rows.Err()
}

// Abonnements returns, in catalog order, the events allowed to u's role,
// checked according to their choice or, failing that, the catalog.
func Abonnements(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]Abonnement, error) {
	m, err := choix(ctx, d, u.ID)
	if err != nil {
		return nil, err
	}
	var l []Abonnement
	for _, def := range evenements.Catalogue {
		if !permis(def, u.EstAdmin()) {
			continue
		}
		actif, choisi := m[def.Type]
		if !choisi {
			actif = def.ParDefaut
		}
		l = append(l, Abonnement{Type: def.Type, Actif: actif || def.Obligatoire, Obligatoire: def.Obligatoire})
	}
	return l, nil
}

// EcrireAbonnements records u's choices: the allowed events present in
// actifs are checked, the others go to actif = 0; a mandatory event stays
// checked.
func EcrireAbonnements(ctx context.Context, d *app.Deps, u *app.Utilisateur, actifs []evenements.Type) error {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	for _, def := range evenements.Catalogue {
		if !permis(def, u.EstAdmin()) {
			continue
		}
		actif := def.Obligatoire || slices.Contains(actifs, def.Type)
		if _, err := tx.ExecContext(ctx, `INSERT INTO abonnements (utilisateur_id, evenement, actif, maj_le) VALUES (?, ?, ?, ?)
			ON CONFLICT (utilisateur_id, evenement) DO UPDATE SET actif = excluded.actif, maj_le = excluded.maj_le`,
			u.ID, string(def.Type), actif, maintenant); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// destinataire is a user to notify by mail.
type destinataire struct {
	id                 int64
	email, nom, langue string
}

// destinataires returns the users to notify of e: those of its audience
// (for a site event, those who see the box's current site), active,
// subscribed or, without a choice, subscribed by default. The subject of
// a mandatory event is always notified.
func (s *service) destinataires(ctx context.Context, e evenements.Evenement) ([]destinataire, error) {
	def, ok := evenements.Definir(e.Type)
	if !ok {
		return nil, nil
	}
	d := s.d
	var site *int64
	if e.BoitierID != nil {
		var id sql.NullInt64
		err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ?`, *e.BoitierID).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if id.Valid {
			site = &id.Int64
		}
	}
	choisis := map[int64]bool{}
	rows, err := d.DB.QueryContext(ctx, `SELECT utilisateur_id, actif FROM abonnements WHERE evenement = ?`, string(e.Type))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var actif bool
		if err := rows.Scan(&id, &actif); err != nil {
			rows.Close()
			return nil, err
		}
		choisis[id] = actif
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	type candidat struct {
		destinataire
		u     app.Utilisateur
		actif bool
	}
	var cs []*candidat
	index := map[int64]*candidat{}
	rows, err = d.DB.QueryContext(ctx, `SELECT id, email, nom, role, tous_sites, langue, actif AND desactive_le IS NULL FROM utilisateurs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		c := &candidat{}
		if err := rows.Scan(&c.id, &c.email, &c.nom, &c.u.Role, &c.u.TousSites, &c.langue, &c.actif); err != nil {
			rows.Close()
			return nil, err
		}
		c.u.ID = c.id
		cs = append(cs, c)
		index[c.id] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = d.DB.QueryContext(ctx, `SELECT DISTINCT utilisateur_id, site_id FROM sites_visibles`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var u, sid int64
		if err := rows.Scan(&u, &sid); err != nil {
			rows.Close()
			return nil, err
		}
		if c, ok := index[u]; ok {
			c.u.Sites = append(c.u.Sites, sid)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var res []destinataire
	for _, c := range cs {
		sujet := def.Audience&evenements.AudienceCompte != 0 && e.SujetID != nil && *e.SujetID == c.id
		admin := def.Audience&evenements.AudienceAdmin != 0 && c.u.EstAdmin()
		duSite := def.Audience&evenements.AudienceSite != 0 && auth.PeutVoirSite(&c.u, site)
		switch {
		case !sujet && !admin && !duSite:
			continue
		case def.Obligatoire && sujet:
			res = append(res, c.destinataire)
			continue
		case !c.actif:
			continue
		}
		abonne, choisi := choisis[c.id]
		if !choisi {
			abonne = def.ParDefaut
		}
		if abonne {
			res = append(res, c.destinataire)
		}
	}
	return res, nil
}
