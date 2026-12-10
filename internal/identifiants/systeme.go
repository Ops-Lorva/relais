package identifiants

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// SecretsSysteme returns the values of credential id for an execution
// launched by the hub without a user (executions.LancerSysteme: prepared
// operation, automatic reread) to box boitierID, console port port ("":
// none). The credential must be within the box's scope (its site, itself,
// this port), neither removed nor archived (never a global); ErrRefuse
// otherwise. Checking the connection (declared on the box) stays with
// the caller. Logs journal.credential_used, actor "système",
// with motif (execution, script), never a value.
func SecretsSysteme(ctx context.Context, d *app.Deps, boitierID int64, port string, id int64, motif string) (map[string]string, error) {
	return SecretsPour(ctx, d, nil, boitierID, port, id, motif)
}

// SecretsPour returns, like SecretsSysteme, the values of credential id
// chosen by the hub for an execution attributed to u (reread or deletion
// requested from a page: executions.LancerPour); the log carries u's
// name (nil: "système"). u's right on the box stays with the caller.
func SecretsPour(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, port string, id int64, motif string) (map[string]string, error) {
	var nom string
	err := d.DB.QueryRowContext(ctx, `SELECT i.nom FROM identifiants i, boitiers b WHERE `+dansLaPortee, id, boitierID, port, port).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRefuse
	}
	if err != nil {
		return nil, err
	}
	s, err := ouvrir(ctx, d, id)
	if err != nil {
		return nil, err
	}
	acteurID, acteur := (*int64)(nil), "système"
	if u != nil {
		acteurID, acteur = &u.ID, u.Nom
	}
	if err := journal.Ecrire(ctx, d.DB, acteurID, acteur, &boitierID, "journal.credential_used", nom+" · "+motif); err != nil {
		log.Printf("identifiants: journal : %v", err)
	}
	return s, nil
}

// dansLaPortee: credential i (?), in service, is within the scope of box
// b (?) in service, console port ? (twice; "": none).
const dansLaPortee = `i.id = ? AND b.id = ? AND i.retire_le IS NULL AND i.archive_le IS NULL AND b.revoque_le IS NULL AND (
	(i.portee = 'site' AND i.site_id = b.site_id) OR (i.portee = 'boitier' AND i.boitier_id = b.id)
	OR (i.portee = 'port' AND i.boitier_id = b.id AND ? != '' AND i.port_id = ?))`

// Apercu tells, of a credential, its user and the secrets it carries,
// without unsealing them.
type Apercu struct {
	Utilisateur     string
	Cle, MotDePasse bool
}

// ApercuPour returns the preview of credential id within the box's scope
// (ErrRefuse otherwise), like SecretsPour: only the user is unsealed,
// nothing is logged. The SSH terminal uses it to present itself to the
// device, then only reads the secrets (SecretsPour) after the host key is
// verified.
func ApercuPour(ctx context.Context, d *app.Deps, boitierID int64, port string, id int64) (Apercu, error) {
	var user []byte
	var a Apercu
	err := d.DB.QueryRowContext(ctx, `SELECT i.utilisateur, IFNULL(length(i.cle_ssh), 0) > 0, IFNULL(length(i.mdp), 0) > 0
		FROM identifiants i, boitiers b WHERE `+dansLaPortee, id, boitierID, port, port).Scan(&user, &a.Cle, &a.MotDePasse)
	if errors.Is(err, sql.ErrNoRows) {
		return Apercu{}, ErrRefuse
	}
	if err != nil {
		return Apercu{}, err
	}
	if len(user) > 0 {
		clair, err := d.Cles.Ouvrir(user)
		if err != nil {
			return Apercu{}, fmt.Errorf("identifiants: %d, utilisateur illisible", id)
		}
		a.Utilisateur = string(clair)
	}
	return a, nil
}
