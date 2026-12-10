package app

import "context"

type cleUtilisateur struct{}

// AvecUtilisateur returns a context carrying the logged-in user.
func AvecUtilisateur(ctx context.Context, u *Utilisateur) context.Context {
	return context.WithValue(ctx, cleUtilisateur{}, u)
}

// UtilisateurDe returns the logged-in user, or nil if the request is anonymous.
func UtilisateurDe(ctx context.Context) *Utilisateur {
	u, _ := ctx.Value(cleUtilisateur{}).(*Utilisateur)
	return u
}
