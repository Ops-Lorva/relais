package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

// One rule for every password being chosen: 12 characters at least,
// 1024 bytes at most, not only blanks.
func TestCheckNewPassword(t *testing.T) {
	for _, c := range []struct {
		mdp string
		err error
	}{
		{"", ErrPasswordShort},
		{"elevenchars", ErrPasswordShort},
		{"twelve chars", nil},
		{"éééééééééééé", nil},
		{strings.Repeat(" ", 12), ErrPasswordBlank},
		{" \t 　 \n          ", ErrPasswordBlank},
		{strings.Repeat("a", PasswordMaxBytes), nil},
		{strings.Repeat("a", PasswordMaxBytes+1), ErrPasswordLong},
		{strings.Repeat("é", PasswordMaxBytes/2+1), ErrPasswordLong},
		{strings.Repeat("a", 2<<20), ErrPasswordLong},
	} {
		if err := CheckNewPassword(c.mdp); !errors.Is(err, c.err) {
			t.Errorf("%.20q (%d bytes): %v, want %v", c.mdp, len(c.mdp), err, c.err)
		}
	}
	ctx := i18n.AvecLangue(context.Background(), "en")
	for _, err := range []error{ErrPasswordShort, ErrPasswordLong, ErrPasswordBlank} {
		if m, ok := PasswordErrorMessage(ctx, err); !ok || m == "" || strings.Contains(m, "password.error") {
			t.Errorf("message of %v: %q %v", err, m, ok)
		}
	}
	if _, ok := PasswordErrorMessage(ctx, errors.New("other")); ok {
		t.Error("message for another error")
	}
}
