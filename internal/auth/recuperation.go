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

// RevoquerAcces revokes, in tx, what lets account id in without its
// password and second factor: its current SSH keys (retiree_le and
// revoquee_le, migration 999_users_ssh_keys_revoked), its API keys and its
// SSH config token. The rows stay. Returns the fingerprints of the SSH
// keys revoked, for PublierClesRevoquees once tx is committed.
func RevoquerAcces(ctx context.Context, tx *sql.Tx, id, maintenant int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `UPDATE cles_ssh SET retiree_le = ?1, revoquee_le = ?1
		WHERE utilisateur_id = ?2 AND retiree_le IS NULL RETURNING IFNULL(empreinte, '')`, maintenant, id)
	if err != nil {
		return nil, err
	}
	var empreintes []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return nil, err
		}
		if e != "" {
			empreintes = append(empreintes, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, q := range []string{
		`UPDATE cles_api SET revoque_le = ?1 WHERE utilisateur_id = ?2 AND revoque_le IS NULL`,
		`UPDATE jetons_config_ssh SET revoque_le = ?1 WHERE utilisateur_id = ?2 AND revoque_le IS NULL`,
	} {
		if _, err := tx.ExecContext(ctx, q, maintenant, id); err != nil {
			return nil, err
		}
	}
	return empreintes, nil
}

// PublierClesRevoquees publishes utilisateur.cle_retiree for each SSH key
// that RevoquerAcces revoked: internal/acces closes the jumps opened with
// them.
func PublierClesRevoquees(d *app.Deps, id int64, acteurID *int64, acteur string, empreintes []string) {
	for _, e := range empreintes {
		d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurCleRetiree, Quand: time.Now(), SujetID: &id, ActeurID: acteurID,
			Acteur: acteur, Detail: map[string]string{"empreinte": e}})
	}
}

// reinitialiser removes TOTP and passkeys, replaces the recovery codes,
// expires the account's sessions and elevations and revokes its keys
// (RevoquerAcces), in one transaction; then journal and compte.securite.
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
	empreintes, err := RevoquerAcces(ctx, tx, id, maintenant)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	fermerWSFinies(ctx, d)
	PublierClesRevoquees(d, id, acteurID, acteur, empreintes)
	var email string
	d.DB.QueryRowContext(ctx, `SELECT email FROM utilisateurs WHERE id = ?`, id).Scan(&email)
	if err := journal.Ecrire(ctx, d.DB, acteurID, acteur, nil, "journal.2fa_reset", email); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.CompteSecurite, Quand: time.Now(), SujetID: &id, ActeurID: acteurID,
		Acteur: acteur, Detail: map[string]string{"action": "reset"}})
	return nil
}
