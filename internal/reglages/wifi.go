package reglages

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// ErrWifiInvalide signals a refused Wi‑Fi name or password.
var ErrWifiInvalide = errors.New("Wi‑Fi de gestion invalide")

// The installation wizard (auth, which reglages imports) records the
// Wi‑Fi through EnregistrerWifi.
func init() { auth.BrancherWifi(EnregistrerWifi, ErrWifiInvalide) }

// validerWifi adds the valid Wi‑Fi name and password to v (an empty
// password is absent: unchanged) and returns the errors, in ctx's
// language.
func validerWifi(ctx context.Context, v map[string]string, nom, mdp string) []string {
	var errs []string
	if len(nom) < 1 || len(nom) > 32 {
		errs = append(errs, i18n.TC(ctx, "settings.error.wifi_name"))
	} else {
		v[cleWifiNom] = nom
	}
	if mdp != "" {
		if !asciiImprimable(mdp) || len(mdp) < 8 || len(mdp) > 63 {
			errs = append(errs, i18n.TC(ctx, "settings.error.wifi_password"))
		} else {
			v[cleWifiMdp] = mdp
		}
	}
	return errs
}

// EnregistrerWifi validates and records the management Wi‑Fi, then
// broadcasts it to the boxes. An empty password keeps the old one. A
// refused input returns an ErrWifiInvalide error, messages in ctx's
// language, and writes nothing. u nil: actor "système".
func EnregistrerWifi(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, motDePasse string) error {
	v := map[string]string{}
	if errs := validerWifi(ctx, v, strings.TrimSpace(nom), motDePasse); len(errs) > 0 {
		return fmt.Errorf("%w : %s", ErrWifiInvalide, strings.Join(errs, " ; "))
	}
	_, err := enregistrer(ctx, d, u, v, "settings.audit.wifi_updated")
	return err
}
