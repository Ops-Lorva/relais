// Package journal écrit le journal d'audit du hub. Le journal est en
// ajout seul : la base refuse toute modification ou suppression.
package journal

import (
	"context"
	"database/sql"
	"time"
)

// Ecrire ajoute une ligne au journal. acteurID est nil pour le système ou
// un boîtier ; acteur est le nom affiché (« Bruno », « système »,
// « Relais-04 »). boitierID est nil si l'action ne vise pas un boîtier.
func Ecrire(ctx context.Context, db *sql.DB, acteurID *int64, acteur string, boitierID *int64, action, detail string) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO journal (quand, acteur_id, acteur, boitier_id, action, detail) VALUES (?, ?, ?, ?, ?, ?)`,
		time.Now().Unix(), acteurID, acteur, boitierID, action, detail)
	return err
}
