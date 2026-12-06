// Package journal écrit le journal d'audit du hub. Le journal est en
// ajout seul : la base refuse toute modification ou suppression.
package journal

import (
	"context"
	"database/sql"
	"sync"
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

// traductions : par action, la fonction qui traduit son détail gardé en
// français (TraduireDetail).
var traductions sync.Map

// TraduireDetail enregistre f, qui rend dans la langue le détail des
// lignes de l'action ; le paquet qui écrit l'action l'appelle dans un init.
func TraduireDetail(action string, f func(langue, detail string) string) {
	traductions.Store(action, f)
}

// Detail rend le détail d'une ligne du journal dans la langue : traduit
// si l'action a enregistré sa traduction, tel quel sinon.
func Detail(langue, action, detail string) string {
	if f, ok := traductions.Load(action); ok {
		return f.(func(string, string) string)(langue, detail)
	}
	return detail
}
