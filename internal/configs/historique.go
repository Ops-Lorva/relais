package configs

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
)

// Version est une configuration gardée.
type Version struct {
	ID           int64
	EquipementID int64 // 0 : à classer
	Equipement   string
	Serie        string
	SiteID       *int64 // site de l'époque
	Site         string
	BoitierID    int64
	Boitier      string
	Type         string
	Nom          string
	NomHote      string
	Taille       int64
	Origine      string
	RecueLe      int64
	RevueLe      int64
	AClasser     bool
	chemin       string
}

const requeteVersions = `SELECT c.id, IFNULL(c.equipement_id, 0), IFNULL(e.nom, ''), IFNULL(c.serie, ''), c.site_id, IFNULL(s.nom, ''),
	IFNULL(c.boitier_id, 0), IFNULL(b.nom, ''), c.type, IFNULL(c.nom, ''), IFNULL(c.nom_hote, ''), IFNULL(c.taille, 0), c.origine,
	c.recue_le, IFNULL(c.revue_le, c.recue_le), c.a_classer, c.chemin
	FROM configs c LEFT JOIN equipements e ON e.id = c.equipement_id LEFT JOIN sites s ON s.id = c.site_id
	LEFT JOIN boitiers b ON b.id = c.boitier_id`

type scanneur interface{ Scan(...any) error }

func scannerVersion(r scanneur) (Version, error) {
	var v Version
	var site sql.NullInt64
	err := r.Scan(&v.ID, &v.EquipementID, &v.Equipement, &v.Serie, &site, &v.Site, &v.BoitierID, &v.Boitier, &v.Type, &v.Nom,
		&v.NomHote, &v.Taille, &v.Origine, &v.RecueLe, &v.RevueLe, &v.AClasser, &v.chemin)
	if site.Valid {
		v.SiteID = &site.Int64
	}
	return v, err
}

// errIntrouvable : version absente ou hors des sites de l'utilisateur.
var errIntrouvable = errors.New("configs: version introuvable")

// versionVisible rend la version si u voit son site (celui de l'époque).
func versionVisible(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (Version, error) {
	v, err := scannerVersion(d.DB.QueryRowContext(ctx, requeteVersions+` WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return v, errIntrouvable
	}
	if err != nil {
		return v, err
	}
	if !auth.PeutVoirSite(u, v.SiteID) {
		return Version{}, errIntrouvable
	}
	return v, nil
}

// versions rend les versions visibles par u qui répondent au filtre, les
// plus récentes d'abord, limite au plus.
func versions(ctx context.Context, d *app.Deps, u *app.Utilisateur, filtre string, limite int, args ...any) ([]Version, error) {
	rows, err := d.DB.QueryContext(ctx, requeteVersions+` WHERE `+filtre+` ORDER BY c.recue_le DESC, c.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Version
	for rows.Next() && len(l) < limite {
		v, err := scannerVersion(rows)
		if err != nil {
			return nil, err
		}
		if auth.PeutVoirSite(u, v.SiteID) {
			l = append(l, v)
		}
	}
	return l, rows.Err()
}

// peutAfficherSecrets : « Afficher les secrets » est réservé aux admins et
// aux techniciens du site de la version ; une version sans site, aux
// admins.
func peutAfficherSecrets(u *app.Utilisateur, v Version) bool { return duSite(u, v) }

// peutModifier : toute écriture dans configs (classer) suit la même règle
// que l'affichage en clair ; voir la version ne suffit pas.
func peutModifier(u *app.Utilisateur, v Version) bool { return duSite(u, v) }

// duSite : admin, ou technicien ayant droit au site (non nul) de la
// version ; tout autre rôle, jamais.
func duSite(u *app.Utilisateur, v Version) bool {
	switch {
	case u == nil:
		return false
	case u.EstAdmin():
		return true
	case u.Role != "technicien" || v.SiteID == nil:
		return false
	}
	return u.TousSites || slices.Contains(u.Sites, *v.SiteID)
}

// Choix est un équipement proposé pour classer une version.
type Choix struct {
	ID         int64
	Nom, Serie string
}

// equipementsPour rend les équipements (non candidats) où la version peut
// être classée : ceux de son site ; pour une version sans site, ceux de
// son boîtier qui n'ont pas de site. Jamais l'équipement d'un autre site,
// même branché sur le boîtier (boîtier déplacé).
func equipementsPour(ctx context.Context, d *app.Deps, v Version) ([]Choix, error) {
	q, arg := `site_id = ?`, any(v.SiteID)
	if v.SiteID == nil {
		q, arg = `site_id IS NULL AND boitier_id = ?`, v.BoitierID
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, IFNULL(nom, ''), serie FROM equipements WHERE candidat = 0 AND `+q+`
		ORDER BY nom, serie`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Choix
	for rows.Next() {
		var c Choix
		if err := rows.Scan(&c.ID, &c.Nom, &c.Serie); err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, rows.Err()
}
