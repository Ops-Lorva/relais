package auth

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// ErrUtilisateurInconnu: no account for this address or this id.
var ErrUtilisateurInconnu = errors.New("utilisateur inconnu")

// ReinitialiserDeuxFA removes all the factors of the user with address
// email and closes their sessions: they will have to register one at
// their next login. acteur is recorded in the journal ("console" from the
// command line).
func ReinitialiserDeuxFA(ctx context.Context, d *app.Deps, email, acteur string) error {
	var id int64
	err := d.DB.QueryRowContext(ctx, `SELECT id FROM utilisateurs WHERE lower(email) = lower(?)`, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUtilisateurInconnu
	}
	if err != nil {
		return err
	}
	return reinitialiser(ctx, d, id, nil, acteur)
}

// ReinitialiserDeuxFAParID does the same for account utilisateurID, at
// the request of admin u (/users).
func ReinitialiserDeuxFAParID(ctx context.Context, d *app.Deps, utilisateurID int64, u *app.Utilisateur) error {
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM utilisateurs WHERE id = ?`, utilisateurID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrUtilisateurInconnu
	}
	return reinitialiser(ctx, d, utilisateurID, &u.ID, u.Nom)
}

// reinitialiser removes TOTP and passkeys, replaces the recovery codes and
// expires the account's sessions and elevations, in one transaction; then
// journal and compte.securite.
func reinitialiser(ctx context.Context, d *app.Deps, id int64, acteurID *int64, acteur string) error {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	for _, q := range []string{
		`UPDATE totp SET retire_le = ?1 WHERE utilisateur_id = ?2 AND retire_le IS NULL`,
		`UPDATE passkeys SET retiree_le = ?1 WHERE utilisateur_id = ?2 AND retiree_le IS NULL`,
		`UPDATE codes_secours SET remplace_le = ?1 WHERE utilisateur_id = ?2 AND utilise_le IS NULL AND remplace_le IS NULL`,
		`UPDATE elevations SET expire_le = ?1 WHERE expire_le > ?1
			AND session_hash IN (SELECT jeton_hash FROM sessions_web WHERE utilisateur_id = ?2)`,
		`UPDATE sessions_web SET expire_le = ?1 WHERE utilisateur_id = ?2 AND expire_le > ?1`,
	} {
		if _, err := tx.ExecContext(ctx, q, maintenant, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	var email string
	d.DB.QueryRowContext(ctx, `SELECT email FROM utilisateurs WHERE id = ?`, id).Scan(&email)
	if err := journal.Ecrire(ctx, d.DB, acteurID, acteur, nil, "journal.2fa_reset", email); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.CompteSecurite, Quand: time.Now(), SujetID: &id, ActeurID: acteurID,
		Acteur: acteur, Detail: map[string]string{"action": "reset"}})
	return nil
}
