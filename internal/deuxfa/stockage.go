// Package deuxfa: second factor of the hub's accounts. TOTP (RFC 6238),
// passkeys (WebAuthn) and recovery codes, with their storage. The package
// mounts no page: the login and /profile/security call it.
package deuxfa

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Package errors.
var (
	// ErrDernierFacteur: removing this factor would leave the account without
	// a confirmed TOTP or a passkey.
	ErrDernierFacteur = errors.New("dernier facteur du compte")
	// ErrFacteurInconnu: factor absent, already removed or of another
	// account.
	ErrFacteurInconnu = errors.New("facteur inconnu")
	// ErrCodeRefuse: wrong TOTP code at confirmation.
	ErrCodeRefuse = errors.New("code refusé")
)

// Facteurs are an account's current factors.
type Facteurs struct {
	TOTP            []TOTP
	Passkeys        []Passkey
	SecoursRestants int
}

// TOTP is a confirmed authenticator app.
type TOTP struct {
	ID     int64
	Nom    string
	CreeLe int64
}

// Passkey is an active passkey; UtiliseeLe is 0 if it has never been
// used.
type Passkey struct {
	ID                 int64
	Nom                string
	CreeLe, UtiliseeLe int64
}

// Lister returns the account's confirmed TOTPs, active passkeys and
// number of remaining recovery codes.
func Lister(ctx context.Context, d *app.Deps, utilisateurID int64) (Facteurs, error) {
	var f Facteurs
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, IFNULL(cree_le, 0) FROM totp
		WHERE utilisateur_id = ? AND confirme_le IS NOT NULL AND retire_le IS NULL ORDER BY id`, utilisateurID)
	if err != nil {
		return f, err
	}
	for rows.Next() {
		var t TOTP
		if err := rows.Scan(&t.ID, &t.Nom, &t.CreeLe); err != nil {
			rows.Close()
			return f, err
		}
		f.TOTP = append(f.TOTP, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return f, err
	}
	rows, err = d.DB.QueryContext(ctx, `SELECT id, nom, IFNULL(cree_le, 0), IFNULL(utilisee_le, 0) FROM passkeys
		WHERE utilisateur_id = ? AND retiree_le IS NULL ORDER BY id`, utilisateurID)
	if err != nil {
		return f, err
	}
	for rows.Next() {
		var p Passkey
		if err := rows.Scan(&p.ID, &p.Nom, &p.CreeLe, &p.UtiliseeLe); err != nil {
			rows.Close()
			return f, err
		}
		f.Passkeys = append(f.Passkeys, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return f, err
	}
	err = d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM codes_secours
		WHERE utilisateur_id = ? AND utilise_le IS NULL AND remplace_le IS NULL`, utilisateurID).Scan(&f.SecoursRestants)
	return f, err
}

type requeteur interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// nombreFacteurs counts the confirmed TOTPs and the active passkeys.
func nombreFacteurs(ctx context.Context, q requeteur, utilisateurID int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM totp WHERE utilisateur_id = ?1 AND confirme_le IS NOT NULL AND retire_le IS NULL) +
		(SELECT COUNT(*) FROM passkeys WHERE utilisateur_id = ?1 AND retiree_le IS NULL)`, utilisateurID).Scan(&n)
	return n, err
}

// AuMoinsUn says whether the account has a confirmed TOTP or an active
// passkey.
func AuMoinsUn(ctx context.Context, d *app.Deps, utilisateurID int64) (bool, error) {
	n, err := nombreFacteurs(ctx, d.DB, utilisateurID)
	return n > 0, err
}

// RetirerTOTP removes a TOTP from the account (retire_le, the row stays).
// ErrDernierFacteur if it was the last factor; an unconfirmed TOTP is not
// a factor and can always be removed.
func RetirerTOTP(ctx context.Context, d *app.Deps, utilisateurID, id int64) error {
	return retirer(ctx, d, utilisateurID, id,
		`SELECT confirme_le IS NOT NULL FROM totp WHERE id = ? AND utilisateur_id = ? AND retire_le IS NULL`,
		`UPDATE totp SET retire_le = ? WHERE id = ?`)
}

// RetirerPasskey removes a passkey from the account (retiree_le, the row
// stays); ErrDernierFacteur if it was the last factor.
func RetirerPasskey(ctx context.Context, d *app.Deps, utilisateurID, id int64) error {
	return retirer(ctx, d, utilisateurID, id,
		`SELECT 1 FROM passkeys WHERE id = ? AND utilisateur_id = ? AND retiree_le IS NULL`,
		`UPDATE passkeys SET retiree_le = ? WHERE id = ?`)
}

// retirer reads through lire whether the factor exists and counts, and
// removes it through maj, in a transaction.
func retirer(ctx context.Context, d *app.Deps, utilisateurID, id int64, lire, maj string) error {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var compte bool
	if err := tx.QueryRowContext(ctx, lire, id, utilisateurID).Scan(&compte); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFacteurInconnu
		}
		return err
	}
	if compte {
		n, err := nombreFacteurs(ctx, tx, utilisateurID)
		if err != nil {
			return err
		}
		if n <= 1 {
			return ErrDernierFacteur
		}
	}
	if _, err := tx.ExecContext(ctx, maj, time.Now().Unix(), id); err != nil {
		return err
	}
	return tx.Commit()
}
