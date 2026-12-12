package auth

import (
	"context"
	"database/sql"
	"errors"
	"log"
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

// mdpEchec counts a failed password of the account at maintenant, in one
// statement: simultaneous failures are all counted.
func mdpEchec(ctx context.Context, d *app.Deps, id int64, maintenant time.Time) error {
	const n = `CASE WHEN auth_throttles.updated_at < ?4 THEN 1 ELSE auth_throttles.failures + 1 END`
	_, err := d.DB.ExecContext(ctx, `INSERT INTO auth_throttles (user_id, kind, failures, locked_until, updated_at) VALUES (?1, ?2, 1, 0, ?3)
		ON CONFLICT (user_id, kind) DO UPDATE SET
			failures = `+n+`,
			locked_until = CASE WHEN `+n+` < ?5 THEN 0
				WHEN `+n+` - ?5 < 8 THEN ?3 + min(?6 << (`+n+` - ?5), ?7) ELSE ?3 + ?7 END,
			updated_at = ?3`,
		id, kindPassword, maintenant.Unix(), maintenant.Add(-mdpOubli).Unix(),
		mdpLibres, int64(mdpDelai/time.Second), int64(mdpDelaiMax/time.Second))
	return err
}

// mdpReussite clears the account's password throttle.
func mdpReussite(ctx context.Context, d *app.Deps, id int64) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE auth_throttles SET failures = 0, locked_until = 0 WHERE user_id = ? AND kind = ? AND (failures > 0 OR locked_until > 0)`,
		id, kindPassword)
	return err
}

// CheckCurrentPassword checks mdp, typed again from adresse by the
// signed-in owner of account id whose hash is hash, under the login's
// per-account throttle: a held-back account answers false, as a wrong
// password would, a wrong password counts and a right one clears.
func CheckCurrentPassword(ctx context.Context, d *app.Deps, id int64, hash, mdp, adresse string) (bool, error) {
	retenu, err := mdpRetenu(ctx, d, id, adresse, horloge())
	if err != nil {
		return false, err
	}
	bon := VerifierMotDePasse(hash, mdp)
	if bon && !retenu {
		if retenu, err = mdpRetenu(ctx, d, id, adresse, horloge()); err != nil {
			return false, err
		}
	}
	switch {
	case retenu:
		return false, nil
	case !bon:
		return false, mdpEchec(ctx, d, id, horloge())
	}
	return true, mdpReussite(ctx, d, id)
}

// ClearPasswordThrottle clears the account's password throttle within
// tx: a password reset by link proved the mailbox, the failures before it
// no longer hold the account back.
func ClearPasswordThrottle(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE auth_throttles SET failures = 0, locked_until = 0 WHERE user_id = ? AND kind = ? AND (failures > 0 OR locked_until > 0)`,
		id, kindPassword)
	return err
}

// echecs counts second-factor failures per account: echecsMax attempts
// without a success, none of them more than echecsFenetre after the one
// before, lock the account for dureeBlocage. Each attempt is counted
// before its check (reserver) and refunded by a success, so that a burst
// of simultaneous attempts gets no more than echecsMax checks. Kept in the
// database; a read or write error is logged and counts as "not locked", as
// the limits per address still apply.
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

// attente returns how long the account stays locked after maintenant; 0
// when it is not locked or on a read error.
func (e *echecs) attente(id int64, maintenant time.Time) time.Duration {
	var jusqua int64
	err := e.d.DB.QueryRowContext(context.Background(), `SELECT locked_until FROM auth_throttles WHERE user_id = ? AND kind = ?`,
		id, kindSecondFactor).Scan(&jusqua)
	if err != nil || maintenant.Unix() >= jusqua {
		return 0
	}
	return time.Unix(jusqua, 0).Sub(maintenant)
}

// reserver counts an attempt of the account at maintenant, in one
// statement, and says whether it may be checked: the account is not
// locked and the attempt is within the first echecsMax. rang is the
// attempt's rank, for noter; 0 after an error.
func (e *echecs) reserver(id int64, maintenant time.Time) (rang int64, ok bool) {
	var jusqua int64
	err := e.d.DB.QueryRowContext(context.Background(), `INSERT INTO auth_throttles (user_id, kind, failures, updated_at) VALUES (?1, ?2, 1, ?3)
		ON CONFLICT (user_id, kind) DO UPDATE SET
			failures = CASE WHEN auth_throttles.locked_until > ?3 THEN auth_throttles.failures
				WHEN auth_throttles.updated_at <= ?4 THEN 1 ELSE auth_throttles.failures + 1 END,
			updated_at = CASE WHEN auth_throttles.locked_until > ?3 THEN auth_throttles.updated_at ELSE ?3 END
		RETURNING failures, locked_until`,
		id, kindSecondFactor, maintenant.Unix(), maintenant.Add(-echecsFenetre).Unix()).Scan(&rang, &jusqua)
	if err != nil {
		log.Printf("auth: second-factor failures: %v", err)
		return 0, true
	}
	return rang, maintenant.Unix() >= jusqua && rang <= echecsMax
}

// noter records the failure of the attempt of rank rang and says whether
// it has just locked the account: the last attempt of the budget locks it.
func (e *echecs) noter(id, rang int64, maintenant time.Time) bool {
	if rang != echecsMax {
		return false
	}
	if _, err := e.d.DB.ExecContext(context.Background(), `UPDATE auth_throttles SET failures = 0, failures_at = '', locked_until = ?, updated_at = ?
		WHERE user_id = ? AND kind = ?`, maintenant.Add(dureeBlocage).Unix(), maintenant.Unix(), id, kindSecondFactor); err != nil {
		log.Printf("auth: second-factor failures: %v", err)
		return false
	}
	return true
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
