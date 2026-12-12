package auth

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

// PasswordMaxBytes bounds a password being chosen. Argon2id reads the
// whole password (no truncation, unlike bcrypt's 72 bytes): the bound
// only keeps a form from making the hub hash megabytes.
const PasswordMaxBytes = 1024

var (
	ErrPasswordShort = errors.New("password too short")
	ErrPasswordLong  = errors.New("password too long")
	ErrPasswordBlank = errors.New("password made of blanks only")
)

// CheckNewPassword is the rule of every password being chosen: setup,
// account creation, invitation, reset and change from the account. The
// login does not apply it, so that an older password still opens.
func CheckNewPassword(mdp string) error {
	switch {
	case len(mdp) > PasswordMaxBytes:
		return ErrPasswordLong
	case utf8.RuneCountInString(mdp) < LongueurMinMotDePasse:
		return ErrPasswordShort
	case strings.TrimSpace(mdp) == "":
		return ErrPasswordBlank
	}
	return nil
}

// PasswordErrorMessage returns the displayed text of an error of
// CheckNewPassword, in the request's language; false for another error.
func PasswordErrorMessage(ctx context.Context, err error) (string, bool) {
	switch {
	case errors.Is(err, ErrPasswordShort):
		return i18n.TC(ctx, "password.error.short", LongueurMinMotDePasse), true
	case errors.Is(err, ErrPasswordLong):
		return i18n.TC(ctx, "password.error.long"), true
	case errors.Is(err, ErrPasswordBlank):
		return i18n.TC(ctx, "password.error.blank"), true
	}
	return "", false
}
