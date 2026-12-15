package identifiants

import (
	"context"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// FillChoices returns the credentials of the site that u sees and that
// hold a password, by name: those the web screen of a box of the site
// can type into a page (internal/ecranweb). No value is unsealed.
func FillChoices(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64) ([]Summary, error) {
	l, err := ListForSite(ctx, d, u, siteID)
	if err != nil {
		return nil, err
	}
	var out []Summary
	for _, s := range l {
		if s.HasPassword {
			out = append(out, s)
		}
	}
	return out, nil
}

// ForWebFill returns the name, user name and password of credential id,
// to be typed into a page of the web screen of a box of site siteID: a
// credential of that site (its own, or of a box or port there today) that
// u sees, holding a password; ErrIntrouvable otherwise. The caller checks
// the reveal's right and elevation, and journals the typing, without any
// value, before it happens: nothing is journaled here.
func ForWebFill(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID, id int64) (name, user, password string, err error) {
	i, err := lire(ctx, d, id)
	if err != nil {
		return "", "", "", err
	}
	if i.site == nil || *i.site != siteID || !visible(u, i) || !i.Definis["mdp"] {
		return "", "", "", ErrIntrouvable
	}
	v, err := ouvrir(ctx, d, id)
	if err != nil {
		return "", "", "", err
	}
	defer clear(v)
	return i.Nom, v[agentproto.ChampUser], v[agentproto.ChampPass], nil
}
