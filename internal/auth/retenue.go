package auth

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Per-account throttles, kept in auth_throttles so that a restart of the
// hub does not hand an attacker a fresh budget. The limits per address
// stay in memory (limiteur).
const (
	// kindPassword: failed passwords of an account, whatever the address.
	kindPassword = "password"
	// kindSecondFactor: second-factor failures (echecs).
	kindSecondFactor = "second_factor"
)

// Password throttle of an account: mdpLibres failures in a row pass, then
// each failure holds the account back for mdpDelai, doubled at each new
// failure up to mdpDelaiMax. The delay never exceeds mdpDelaiMax, a
// success clears it and mdpOubli without failure forgets the count: an
// attacker slows an account down, never locks it for good. An address
// that signed in to the account within adresseConnue is not held back
// (it keeps the limit per address).
const (
	mdpLibres     = 5
	mdpDelai      = time.Minute
	mdpDelaiMax   = 15 * time.Minute
	mdpOubli      = 24 * time.Hour
	adresseConnue = 30 * 24 * time.Hour
)

// retenueGardee: a purged row is one whose lockout is over and whose last
// failure is older than this.
const retenueGardee = 24 * time.Hour

// mdpRetenu says whether the account's passwords are held back at
// maintenant for a sign-in from adresse.
func mdpRetenu(ctx context.Context, d *app.Deps, id int64, adresse string, maintenant time.Time) (bool, error) {
	var jusqua int64
	err := d.DB.QueryRowContext(ctx, `SELECT locked_until FROM auth_throttles WHERE user_id = ? AND kind = ?`, id, kindPassword).Scan(&jusqua)
	if errors.Is(err, sql.ErrNoRows) || err == nil && maintenant.Unix() >= jusqua {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var n int
	err = d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal WHERE acteur_id = ? AND action = 'journal.login' AND detail = ? AND quand > ?`,
		id, adresse, maintenant.Add(-adresseConnue).Unix()).Scan(&n)
	return n == 0, err
}

// mdpEchec counts a failed password of the account at maintenant.
func mdpEchec(ctx context.Context, d *app.Deps, id int64, maintenant time.Time) error {
	var n, derniere int64
	err := d.DB.QueryRowContext(ctx, `SELECT failures, updated_at FROM auth_throttles WHERE user_id = ? AND kind = ?`, id, kindPassword).Scan(&n, &derniere)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if maintenant.Sub(time.Unix(derniere, 0)) > mdpOubli {
		n = 0
	}
	n++
	var jusqua int64
	if n >= mdpLibres {
		delai := mdpDelaiMax
		if k := n - mdpLibres; k < 8 {
			delai = min(mdpDelai<<k, mdpDelaiMax)
		}
		jusqua = maintenant.Add(delai).Unix()
	}
	_, err = d.DB.ExecContext(ctx, `INSERT INTO auth_throttles (user_id, kind, failures, locked_until, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id, kind) DO UPDATE SET failures = excluded.failures, locked_until = excluded.locked_until, updated_at = excluded.updated_at`,
		id, kindPassword, n, jusqua, maintenant.Unix())
	return err
}

// mdpReussite clears the account's password throttle.
func mdpReussite(ctx context.Context, d *app.Deps, id int64) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE auth_throttles SET failures = 0, locked_until = 0 WHERE user_id = ? AND kind = ? AND (failures > 0 OR locked_until > 0)`,
		id, kindPassword)
	return err
}

// ClearPasswordThrottle clears the account's password throttle within
// tx: a password reset by link proved the mailbox, the failures before it
// no longer hold the account back.
func ClearPasswordThrottle(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE auth_throttles SET failures = 0, locked_until = 0 WHERE user_id = ? AND kind = ? AND (failures > 0 OR locked_until > 0)`,
		id, kindPassword)
	return err
}

// echecs counts second-factor failures per account: echecsMax within
// echecsFenetre lock the account for dureeBlocage. Kept in the database;
// a read or write error is logged and counts as "not locked", as the
// limits per address still apply.
type echecs struct{ d *app.Deps }

// bloque says whether the account is locked at instant maintenant.
func (e *echecs) bloque(id int64, maintenant time.Time) bool {
	var jusqua int64
	err := e.d.DB.QueryRowContext(context.Background(), `SELECT locked_until FROM auth_throttles WHERE user_id = ? AND kind = ?`,
		id, kindSecondFactor).Scan(&jusqua)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("auth: second-factor lockout: %v", err)
	}
	return maintenant.Unix() < jusqua
}

// noter counts a failure and says whether it has just locked the account.
// The failures of the window are kept as Unix seconds in failures_at.
func (e *echecs) noter(id int64, maintenant time.Time) bool {
	ctx := context.Background()
	var liste string
	err := e.d.DB.QueryRowContext(ctx, `SELECT failures_at FROM auth_throttles WHERE user_id = ? AND kind = ?`, id, kindSecondFactor).Scan(&liste)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("auth: second-factor failures: %v", err)
		return false
	}
	limite := maintenant.Add(-echecsFenetre).Unix()
	var recents []string
	for _, s := range strings.Split(liste, ",") {
		if t, err := strconv.ParseInt(s, 10, 64); err == nil && t > limite {
			recents = append(recents, s)
		}
	}
	recents = append(recents, strconv.FormatInt(maintenant.Unix(), 10))
	var jusqua int64
	bloque := len(recents) >= echecsMax
	if bloque {
		recents, jusqua = nil, maintenant.Add(dureeBlocage).Unix()
	}
	if _, err := e.d.DB.ExecContext(ctx, `INSERT INTO auth_throttles (user_id, kind, failures, failures_at, locked_until, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, kind) DO UPDATE SET failures = excluded.failures, failures_at = excluded.failures_at,
			locked_until = CASE WHEN excluded.locked_until > 0 THEN excluded.locked_until ELSE auth_throttles.locked_until END,
			updated_at = excluded.updated_at`,
		id, kindSecondFactor, len(recents), strings.Join(recents, ","), jusqua, maintenant.Unix()); err != nil {
		log.Printf("auth: second-factor failures: %v", err)
	}
	return bloque
}

// reussite clears the account's failures (not a running lockout).
func (e *echecs) reussite(id int64) {
	if _, err := e.d.DB.ExecContext(context.Background(), `UPDATE auth_throttles SET failures = 0, failures_at = '' WHERE user_id = ? AND kind = ? AND failures > 0`,
		id, kindSecondFactor); err != nil {
		log.Printf("auth: second-factor failures: %v", err)
	}
}

// PurgerRetenues deletes the throttles that no longer hold anything back
// at now: lockout over and no failure for retenueGardee. Returns their
// number.
func PurgerRetenues(ctx context.Context, d *app.Deps, now time.Time) (int64, error) {
	res, err := d.DB.ExecContext(ctx, `DELETE FROM auth_throttles WHERE locked_until <= ? AND updated_at < ?`,
		now.Unix(), now.Add(-retenueGardee).Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Demarrer starts, until ctx is cancelled, the hourly purge of the
// throttles that no longer hold anything back (PurgerRetenues).
func Demarrer(ctx context.Context, d *app.Deps) {
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if _, err := PurgerRetenues(ctx, d, now); err != nil {
					log.Printf("auth: throttle purge: %v", err)
				}
			}
		}
	}()
}
