// Package journal writes the hub's audit log. The log is append-only: the
// database refuses any modification or deletion.
package journal

import (
	"context"
	"database/sql"
	"sync"
	"time"
)

// Ecrire adds a line to the log. acteurID is nil for the system or a box;
// acteur is the displayed name ("Bruno", "système", "Relais-04").
// boitierID is nil if the action does not target a box.
// The line is also copied out of the database (CopierVers), even when
// the database refuses it.
func Ecrire(ctx context.Context, db *sql.DB, acteurID *int64, acteur string, boitierID *int64, action, detail string) error {
	quand := time.Now()
	copier(quand, acteurID, acteur, boitierID, action, detail)
	_, err := db.ExecContext(ctx,
		`INSERT INTO journal (quand, acteur_id, acteur, boitier_id, action, detail) VALUES (?, ?, ?, ?, ?, ?)`,
		quand.Unix(), acteurID, acteur, boitierID, action, detail)
	return err
}

// traductions: per action, the function that translates its detail kept
// in French (TraduireDetail).
var traductions sync.Map

// TraduireDetail registers f, which returns in the language the detail of
// the action's lines; the package that writes the action calls it in an
// init.
func TraduireDetail(action string, f func(langue, detail string) string) {
	traductions.Store(action, f)
}

// Detail returns the detail of a log line in the language: translated if
// the action has registered its translation, as is otherwise.
func Detail(langue, action, detail string) string {
	if f, ok := traductions.Load(action); ok {
		return f.(func(string, string) string)(langue, detail)
	}
	return detail
}
