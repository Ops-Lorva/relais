package identifiants

import (
	"context"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Exporte is a credential and its values, per column (Colonnes).
type Exporte struct {
	Nom, Cible string
	Valeurs    map[string]string
}

// Colonnes returns the value columns of a credential, in order; their
// label is credentials.field.<colonne>.
func Colonnes() []string {
	l := make([]string, len(champs))
	for k, c := range champs {
		l[k] = c.Colonne
	}
	return l
}

// Exporter returns the site's credentials and their values, for the
// handover of its documentation: to whoever has the right to display the
// values, under elevation (ErrRefuse otherwise). The export is logged
// before any read, without any value: no export without a trace.
func Exporter(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, nomSite string) ([]Exporte, error) {
	if u == nil || !u.Peut(droits.IdentifiantsVoir) || !auth.Eleve(ctx) {
		return nil, ErrRefuse
	}
	l, err := lister(ctx, d, u, siteID)
	if err != nil {
		return nil, err
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.credentials_exported", nomSite); err != nil {
		return nil, err
	}
	var x []Exporte
	for _, i := range l {
		v, err := ouvrir(ctx, d, i.ID)
		if err != nil {
			return nil, err
		}
		e := Exporte{Nom: i.Nom, Cible: i.Cible, Valeurs: map[string]string{}}
		for _, c := range champs {
			e.Valeurs[c.Colonne] = v[c.Cle]
		}
		clear(v)
		x = append(x, e)
	}
	return x, nil
}
