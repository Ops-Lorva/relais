package identifiants

import (
	"context"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Summary describes a vault credential without any of its values: which
// fields are set, never what they hold.
type Summary struct {
	ID            int64
	Name          string
	Scope, Target string
	HasUsername   bool
	HasPassword   bool
	HasEnable     bool
	HasSSHKey     bool
	HasSNMP       bool
}

// ListForSite returns the credentials of the site that u sees, by name,
// as the site's credentials page lists them. No value is unsealed and
// nothing is written to the journal.
func ListForSite(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64) ([]Summary, error) {
	l, err := lister(ctx, d, u, siteID)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(l))
	for _, i := range l {
		out = append(out, Summary{
			ID: i.ID, Name: i.Nom, Scope: i.Portee, Target: i.Cible,
			HasUsername: i.Definis["utilisateur"], HasPassword: i.Definis["mdp"],
			HasEnable: i.Definis["enable"], HasSSHKey: i.Definis["cle_ssh"], HasSNMP: i.Definis["snmp"],
		})
	}
	return out, nil
}
