package clirequests

// Go mode of an API key (cles_api.go_until, migration
// 995_cles_api_go_mode.sql): while it is on, the key's commands that are
// neither read-only nor hard run without a human's approval in the hub.
// The elevation that turning it on needs, and the journal, are the
// caller's.

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

const (
	// DefaultGoDuration: Go mode without a given duration.
	DefaultGoDuration = 8 * time.Hour
	// MaxGoDuration bounds a given duration.
	MaxGoDuration = 24 * time.Hour
)

// goModeMigration is the migration that adds the Go mode columns.
const goModeMigration = "995_cles_api_go_mode.sql"

// ErrDuration: a duration below one minute or beyond MaxGoDuration.
var ErrDuration = errors.New("clirequests: Go mode duration out of range")

// EnableGo turns Go mode on for key keyID of ownerID, for dur (0:
// DefaultGoDuration), on behalf of byUserID; returns its end (Unix
// seconds). A revoked key, or another account's: ErrNotFound.
func EnableGo(ctx context.Context, d *app.Deps, keyID, ownerID, byUserID int64, dur time.Duration) (int64, error) {
	if dur == 0 {
		dur = DefaultGoDuration
	}
	if dur < time.Minute || dur > MaxGoDuration {
		return 0, ErrDuration
	}
	now := time.Now()
	until := now.Add(dur).Unix()
	res, err := d.DB.ExecContext(ctx, `UPDATE cles_api SET go_until = ?, go_enabled_by = ?, go_enabled_at = ?
		WHERE id = ? AND utilisateur_id = ? AND revoque_le IS NULL`, until, byUserID, now.Unix(), keyID, ownerID)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n == 0 {
		return 0, ErrNotFound
	}
	return until, nil
}

// DisableGo turns Go mode off for key keyID of ownerID. Another
// account's key: ErrNotFound.
func DisableGo(ctx context.Context, d *app.Deps, keyID, ownerID int64) error {
	res, err := d.DB.ExecContext(ctx, `UPDATE cles_api SET go_until = NULL WHERE id = ? AND utilisateur_id = ?`, keyID, ownerID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// GoActive says whether Go mode is on now for key keyID, and until when.
// A revoked, expired or unknown key: off.
func GoActive(ctx context.Context, d *app.Deps, keyID int64) (bool, int64, error) {
	var until sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT go_until FROM cles_api WHERE id = ? AND revoque_le IS NULL
		AND (expires_at IS NULL OR expires_at > ?)`, keyID, time.Now().Unix()).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	if !until.Valid || until.Int64 <= time.Now().Unix() {
		return false, 0, nil
	}
	return true, until.Int64, nil
}
