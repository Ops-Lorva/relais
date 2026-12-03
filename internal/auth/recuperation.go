package auth

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Erreurs de ReinitialiserDeuxFA.
var (
	ErrUtilisateurInconnu  = errors.New("utilisateur inconnu")
	ErrDeuxFANonDisponible = errors.New("double authentification non disponible")
)

// ReinitialiserDeuxFA retire tous les facteurs de l'utilisateur d'adresse
// email et ferme ses sessions : il devra en inscrire un à sa prochaine
// connexion. acteur est noté au journal ("console" en ligne de commande).
func ReinitialiserDeuxFA(ctx context.Context, d *app.Deps, email, acteur string) error {
	var id int64
	err := d.DB.QueryRowContext(ctx, `SELECT id FROM utilisateurs WHERE lower(email) = lower(?)`, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUtilisateurInconnu
	}
	if err != nil {
		return err
	}
	return ErrDeuxFANonDisponible
}
