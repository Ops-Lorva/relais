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

// ErrWifiInvalide signale un nom ou un mot de passe Wi‑Fi refusé.
var ErrWifiInvalide = errors.New("Wi‑Fi de gestion invalide")

// L'assistant d'installation (auth, que reglages importe) enregistre le
// Wi‑Fi par EnregistrerWifi.
func init() { auth.BrancherWifi(EnregistrerWifi, ErrWifiInvalide) }

// validerWifi ajoute à v le nom et le mot de passe Wi‑Fi valides (un mot
// de passe vide est absent : inchangé) et rend les erreurs, dans la langue
// de ctx.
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

// EnregistrerWifi valide et enregistre le Wi‑Fi de gestion, puis le diffuse
// aux boîtiers. Un mot de passe vide laisse l'ancien. Une saisie refusée
// rend une erreur ErrWifiInvalide, messages dans la langue de ctx, et
// n'écrit rien. u nil : acteur « système ».
func EnregistrerWifi(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, motDePasse string) error {
	v := map[string]string{}
	if errs := validerWifi(ctx, v, strings.TrimSpace(nom), motDePasse); len(errs) > 0 {
		return fmt.Errorf("%w : %s", ErrWifiInvalide, strings.Join(errs, " ; "))
	}
	_, err := enregistrer(ctx, d, u, v, "settings.audit.wifi_updated")
	return err
}
