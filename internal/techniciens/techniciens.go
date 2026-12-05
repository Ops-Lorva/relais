// Package techniciens gère les PIN personnels des techniciens et leurs
// identifiants courts, et tient à jour la liste envoyée à chaque boîtier.
package techniciens

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Erreurs rendues aux pages.
var (
	ErrPINFormat          = errors.New("techniciens: le PIN fait 8 à 12 chiffres")
	ErrPINTrivial         = errors.New("techniciens: PIN trop facile à deviner")
	ErrIdentifiantPris    = errors.New("techniciens: identifiant déjà pris")
	ErrIdentifiantFormat  = errors.New("techniciens: identifiant invalide")
	ErrNonDisponible      = errors.New("techniciens: non disponible")
	ErrUtilisateurInconnu = errors.New("techniciens: utilisateur inconnu")
)

// Demarrer lance le recalcul périodique des listes de techniciens et leur
// envoi aux boîtiers, et reçoit les entrées en mode technicien, jusqu'à la
// fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := nouveauService(d)
	s.brancher()
	tic := time.NewTicker(intervalle)
	go func() {
		defer tic.Stop()
		s.boucle(ctx, tic.C)
	}()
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

// PINAChanger dit si le PIN de l'utilisateur date d'avant la règle des 8
// chiffres : accepté, mais à changer (E1 de l'audit v1).
func PINAChanger(ctx context.Context, d *app.Deps, utilisateurID int64) (bool, error) {
	var aChanger bool
	err := d.DB.QueryRowContext(ctx, `SELECT pin_a_changer FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, utilisateurID).Scan(&aChanger)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return aChanger, err
}
