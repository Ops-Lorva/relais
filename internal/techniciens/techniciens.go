// Package techniciens gère les PIN personnels des techniciens et leurs
// identifiants courts, et tient à jour la liste envoyée à chaque boîtier.
package techniciens

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/pin"
)

// Erreurs rendues aux pages.
var (
	ErrPINFormat          = errors.New("techniciens: le PIN fait 6 à 12 chiffres")
	ErrPINTrivial         = errors.New("techniciens: PIN trop facile à deviner")
	ErrIdentifiantPris    = errors.New("techniciens: identifiant déjà pris")
	ErrIdentifiantFormat  = errors.New("techniciens: identifiant invalide")
	ErrNonDisponible      = errors.New("techniciens: non disponible")
	ErrUtilisateurInconnu = errors.New("techniciens: utilisateur inconnu")
)

// Demarrer lance le recalcul périodique des listes de techniciens et leur
// envoi aux boîtiers, jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {}

// TirerPIN tire un nouveau PIN pour u, l'enregistre et le rend : c'est la
// seule fois où il est lisible.
func TirerPIN(ctx context.Context, d *app.Deps, u *app.Utilisateur) (string, error) {
	return "", ErrNonDisponible
}

// ChoisirPIN enregistre le PIN choisi par u ; ErrPINFormat ou ErrPINTrivial
// s'il est refusé.
func ChoisirPIN(ctx context.Context, d *app.Deps, u *app.Utilisateur, p string) error {
	if !pin.Valide(p) {
		return ErrPINFormat
	}
	if pin.Trivial(p) {
		return ErrPINTrivial
	}
	return ErrNonDisponible
}

// Identifiant rend l'identifiant court de l'utilisateur, attribué au
// premier besoin.
func Identifiant(ctx context.Context, d *app.Deps, utilisateurID int64) (string, error) {
	return "", ErrNonDisponible
}

// ChangerIdentifiant remplace l'identifiant court de u ; ErrIdentifiantPris
// ou ErrIdentifiantFormat s'il est refusé.
func ChangerIdentifiant(ctx context.Context, d *app.Deps, u *app.Utilisateur, id string) error {
	return ErrNonDisponible
}

// EtatPIN dit si l'utilisateur a un PIN et depuis quand (secondes Unix).
func EtatPIN(ctx context.Context, d *app.Deps, utilisateurID int64) (defini bool, le int64, err error) {
	var quand sql.NullInt64
	err = d.DB.QueryRowContext(ctx, `SELECT pin_le FROM utilisateurs WHERE id = ?`, utilisateurID).Scan(&quand)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, ErrUtilisateurInconnu
	}
	if err != nil {
		return false, 0, err
	}
	return quand.Valid, quand.Int64, nil
}
