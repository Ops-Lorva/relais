package connexions

// Command access of a declared connection (MCP step 3): the platform of
// the device behind it and the credential the hub logs in with for an
// AI, both set by a person in the hub, never deduced from the equipment
// record, which an API key may edit.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/identifiants"
)

var (
	// ErrPlatform: a platform the command guard does not know.
	ErrPlatform = errors.New("connexions: platform refused")
	// ErrCredential: a credential unknown, removed, or outside the box's
	// scope.
	ErrCredential = errors.New("connexions: credential refused")
)

// Platforms are the platforms a person may set on a connection, in the
// order of the form; none ("") is also accepted.
var Platforms = []cliguard.Platform{cliguard.IOS, cliguard.NXOS, cliguard.ArubaOSSwitch, cliguard.AOSCX, cliguard.Comware, cliguard.Linux}

// DeclaredConnection is a declared address of a box with its command
// access: Value "ssh:<address>" or "telnet:<address>"; Platform "" when
// none is set; CredentialID 0 when none is attached.
type DeclaredConnection struct {
	Value        string
	Platform     string
	CredentialID int64
}

// DeclaredAccess returns the declared addresses of the non-revoked box,
// like Declarees, with their command access.
func DeclaredAccess(ctx context.Context, d *app.Deps, boxID int64) ([]DeclaredConnection, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT c.type, c.adresse, c.platform, IFNULL(c.credential_id, 0)
		FROM connexions_declarees c JOIN boitiers b ON b.id = c.boitier_id
		WHERE c.boitier_id = ? AND c.retiree_le IS NULL AND b.revoque_le IS NULL ORDER BY c.id`, boxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []DeclaredConnection
	for rows.Next() {
		var kind, address string
		var x DeclaredConnection
		if err := rows.Scan(&kind, &address, &x.Platform, &x.CredentialID); err != nil {
			return nil, err
		}
		a, err := netip.ParseAddr(address)
		if err != nil {
			continue
		}
		x.Value = kind + ":" + a.String()
		if !slices.ContainsFunc(l, func(y DeclaredConnection) bool { return y.Value == x.Value }) {
			l = append(l, x)
		}
	}
	return l, rows.Err()
}

// checkAccess checks a platform ("" or one of Platforms) and a credential
// (0, or one within the box's scope).
func checkAccess(ctx context.Context, d *app.Deps, boxID int64, platform string, credential int64) error {
	if platform != "" && !slices.Contains(Platforms, cliguard.Platform(platform)) {
		return ErrPlatform
	}
	if credential == 0 {
		return nil
	}
	if credential < 0 {
		return ErrCredential
	}
	if _, err := identifiants.ApercuPour(ctx, d, boxID, "", credential); errors.Is(err, identifiants.ErrRefuse) {
		return ErrCredential
	} else if err != nil {
		return err
	}
	return nil
}

// SetCommandAccess sets the platform ("": none) and the credential (0:
// none) of declared connection valeur: what an AI may run through it, and
// with which credential. Rights of declaring an address (adresses.gerer or
// ssh.declare), elevation required by the route. A console:
// ErrInconnue. Logged.
func SetCommandAccess(ctx context.Context, d *app.Deps, u *app.Utilisateur, boxID int64, valeur, platform string, credential int64) error {
	if err := adressesPour(ctx, d, u, boxID, droits.AdressesGerer, droits.SSHDeclare); err != nil {
		return err
	}
	c, ok := lireValeur(valeur)
	if !ok || c.console {
		return ErrInconnue
	}
	if err := checkAccess(ctx, d, boxID, platform, credential); err != nil {
		return err
	}
	var id any
	if credential != 0 {
		id = credential
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET platform = ?, credential_id = ?
		WHERE boitier_id = ? AND type = ? AND adresse = ? AND retiree_le IS NULL`, platform, id, boxID, c.typ, c.adresse)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrInconnue
	}
	name := "-"
	if credential != 0 {
		if err := d.DB.QueryRowContext(ctx, `SELECT nom FROM identifiants WHERE id = ?`, credential).Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	journaliser(ctx, d, u, boxID, "connexions.audit.command_access", strings.Join([]string{c.typ + ":" + c.adresse, cmp.Or(platform, "-"), name}, " "))
	return nil
}
