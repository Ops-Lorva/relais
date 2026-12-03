package app

import "context"

type cleUtilisateur struct{}

// AvecUtilisateur rend un contexte portant l'utilisateur connecté.
func AvecUtilisateur(ctx context.Context, u *Utilisateur) context.Context {
	return context.WithValue(ctx, cleUtilisateur{}, u)
}

// UtilisateurDe rend l'utilisateur connecté, ou nil si la requête est anonyme.
func UtilisateurDe(ctx context.Context) *Utilisateur {
	u, _ := ctx.Value(cleUtilisateur{}).(*Utilisateur)
	return u
}
