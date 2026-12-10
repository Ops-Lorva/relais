// Package techniciens manages the technicians' personal PINs and their
// short identifiers, and keeps up to date the list sent to each box.
package techniciens

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Errors returned to the pages.
var (
	ErrPINFormat          = errors.New("techniciens: le PIN fait 8 à 12 chiffres")
	ErrPINTrivial         = errors.New("techniciens: PIN trop facile à deviner")
	ErrIdentifiantPris    = errors.New("techniciens: identifiant déjà pris")
	ErrIdentifiantFormat  = errors.New("techniciens: identifiant invalide")
	ErrNonDisponible      = errors.New("techniciens: non disponible")
	ErrUtilisateurInconnu = errors.New("techniciens: utilisateur inconnu")
)

// Demarrer runs the periodic recomputation of the technician lists and
// their sending to the boxes, and receives the entries into technician
// mode, until the end of ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := nouveauService(d)
	s.brancher()
	tic := time.NewTicker(intervalle)
	go func() {
		defer tic.Stop()
		s.boucle(ctx, tic.C)
	}()
}

// EtatPIN says whether the user has a PIN and since when (Unix seconds).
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

// PINAChanger says whether the user's PIN is from before the 8-digit
// rule: accepted, but to be changed (E1 of the v1 audit).
func PINAChanger(ctx context.Context, d *app.Deps, utilisateurID int64) (bool, error) {
	var aChanger bool
	err := d.DB.QueryRowContext(ctx, `SELECT pin_a_changer FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, utilisateurID).Scan(&aChanger)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return aChanger, err
}
