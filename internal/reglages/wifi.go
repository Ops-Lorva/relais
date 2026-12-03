package reglages

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
)

// ErrWifiInvalide signale un nom ou un mot de passe Wi‑Fi refusé.
var ErrWifiInvalide = errors.New("Wi‑Fi de gestion invalide")

// validerWifi ajoute à v le nom et le mot de passe Wi‑Fi valides (un mot
// de passe vide est absent : inchangé) et rend les erreurs.
func validerWifi(v map[string]string, nom, mdp string) []string {
	var errs []string
	if len(nom) < 1 || len(nom) > 32 {
		errs = append(errs, "Le nom du Wi‑Fi fait 1 à 32 octets")
	} else {
		v[cleWifiNom] = nom
	}
	if mdp != "" {
		if !asciiImprimable(mdp) || len(mdp) < 8 || len(mdp) > 63 {
			errs = append(errs, "Le mot de passe Wi‑Fi fait 8 à 63 caractères ASCII")
		} else {
			v[cleWifiMdp] = mdp
		}
	}
	return errs
}

// EnregistrerWifi valide et enregistre le Wi‑Fi de gestion, puis le diffuse
// aux boîtiers. Un mot de passe vide laisse l'ancien. Une saisie refusée
// rend une erreur ErrWifiInvalide et n'écrit rien. u nil : acteur « système ».
func EnregistrerWifi(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, motDePasse string) error {
	v := map[string]string{}
	if errs := validerWifi(v, strings.TrimSpace(nom), motDePasse); len(errs) > 0 {
		return fmt.Errorf("%w : %s", ErrWifiInvalide, strings.Join(errs, " ; "))
	}
	_, err := enregistrer(ctx, d, u, v, "Wi‑Fi de gestion")
	return err
}
