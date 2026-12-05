package transferts

import (
	"context"
	"database/sql"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
)

// Presence est l'état d'un fichier sur un boîtier.
type Presence struct {
	BoitierID int64
	Boitier   string
	Etat      string // "en_cours" | "pret" | "erreur" | "expire"
	Jusqua    int64
	Erreur    string
}

// Etat rend, pour chaque boîtier visible de u où le fichier a été préparé,
// l'état de sa dernière préparation, par nom de boîtier.
func Etat(ctx context.Context, d *app.Deps, fichierID int64, u *app.Utilisateur) ([]Presence, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, b.nom, t.jusqua, t.pret_le, t.erreur FROM transferts t
		JOIN boitiers b ON b.id = t.boitier_id
		WHERE t.id IN (SELECT MAX(id) FROM transferts WHERE fichier_id = ? AND annule_le IS NULL GROUP BY boitier_id)
		AND b.revoque_le IS NULL AND `+filtre+`
		ORDER BY b.nom COLLATE NOCASE`, append([]any{fichierID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	maintenant := time.Now().Unix()
	var l []Presence
	for rows.Next() {
		var p Presence
		var pret sql.NullInt64
		var erreur sql.NullString
		if err := rows.Scan(&p.BoitierID, &p.Boitier, &p.Jusqua, &pret, &erreur); err != nil {
			return nil, err
		}
		switch {
		case erreur.Valid:
			p.Etat, p.Erreur = "erreur", erreur.String
		case p.Jusqua <= maintenant:
			p.Etat = "expire"
		case pret.Valid:
			p.Etat = "pret"
		default:
			p.Etat = "en_cours"
		}
		l = append(l, p)
	}
	return l, rows.Err()
}
