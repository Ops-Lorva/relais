// Package deuxfa : second facteur des comptes du hub. TOTP (RFC 6238),
// passkeys (WebAuthn) et codes de secours, avec leur stockage. Le paquet
// ne monte aucune page : la connexion et /profile/security l'appellent.
package deuxfa

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Erreurs du paquet.
var (
	// ErrDernierFacteur : retirer ce facteur laisserait le compte sans
	// TOTP confirmé ni passkey.
	ErrDernierFacteur = errors.New("dernier facteur du compte")
	// ErrFacteurInconnu : facteur absent, déjà retiré ou d'un autre compte.
	ErrFacteurInconnu = errors.New("facteur inconnu")
	// ErrCodeRefuse : code TOTP faux à la confirmation.
	ErrCodeRefuse = errors.New("code refusé")
)

// Facteurs sont les facteurs en cours d'un compte.
type Facteurs struct {
	TOTP            []TOTP
	Passkeys        []Passkey
	SecoursRestants int
}

// TOTP est une application d'authentification confirmée.
type TOTP struct {
	ID     int64
	Nom    string
	CreeLe int64
}

// Passkey est une passkey active ; UtiliseeLe vaut 0 si elle n'a jamais
// servi.
type Passkey struct {
	ID                 int64
	Nom                string
	CreeLe, UtiliseeLe int64
}

// Lister rend les TOTP confirmés, les passkeys actives et le nombre de
// codes de secours restants du compte.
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

// nombreFacteurs compte les TOTP confirmés et les passkeys actives.
func nombreFacteurs(ctx context.Context, q requeteur, utilisateurID int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM totp WHERE utilisateur_id = ?1 AND confirme_le IS NOT NULL AND retire_le IS NULL) +
		(SELECT COUNT(*) FROM passkeys WHERE utilisateur_id = ?1 AND retiree_le IS NULL)`, utilisateurID).Scan(&n)
	return n, err
}

// AuMoinsUn dit si le compte a un TOTP confirmé ou une passkey active.
func AuMoinsUn(ctx context.Context, d *app.Deps, utilisateurID int64) (bool, error) {
	n, err := nombreFacteurs(ctx, d.DB, utilisateurID)
	return n > 0, err
}

// RetirerTOTP retire un TOTP du compte (retire_le, la ligne reste).
// ErrDernierFacteur si c'était le dernier facteur ; un TOTP non confirmé
// n'est pas un facteur et se retire toujours.
func RetirerTOTP(ctx context.Context, d *app.Deps, utilisateurID, id int64) error {
	return retirer(ctx, d, utilisateurID, id,
		`SELECT confirme_le IS NOT NULL FROM totp WHERE id = ? AND utilisateur_id = ? AND retire_le IS NULL`,
		`UPDATE totp SET retire_le = ? WHERE id = ?`)
}

// RetirerPasskey retire une passkey du compte (retiree_le, la ligne
// reste) ; ErrDernierFacteur si c'était le dernier facteur.
func RetirerPasskey(ctx context.Context, d *app.Deps, utilisateurID, id int64) error {
	return retirer(ctx, d, utilisateurID, id,
		`SELECT 1 FROM passkeys WHERE id = ? AND utilisateur_id = ? AND retiree_le IS NULL`,
		`UPDATE passkeys SET retiree_le = ? WHERE id = ?`)
}

// retirer lit par lire si le facteur existe et compte, et le retire par
// maj, dans une transaction.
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
