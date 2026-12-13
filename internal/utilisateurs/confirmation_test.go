package utilisateurs

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/Ops-Lorva/relais/internal/auth"
)

// TestSecuriteCompteConfirmationCoupee: with the identity confirmation
// switched off in the hub's settings, the account's security actions
// still ask for the second factor.
func TestSecuriteCompteConfirmationCoupee(t *testing.T) {
	auth.FixerDureeElevation(0)
	t.Cleanup(func() { auth.FixerDureeElevation(auth.DureeElevationDefaut) })
	d, h := hub(t)
	accorderClesAPI(t, d)
	id, c := technicien(t, d, "Lea")
	for _, chemin := range []string{"/profile/api-keys", "/profile/keys", "/profile/pin", "/profile/ssh-config/token"} {
		if w := requete(h, "POST", chemin, url.Values{"nom": {"Poste"}}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sans jeton : %d", chemin, w.Code)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = ?`, id); n != 0 {
		t.Fatal("clé d'API créée sans second facteur")
	}
	if w := requete(h, "POST", "/profile/api-keys", url.Values{"nom": {"Poste"}, "elevation": {eleve(t, d, c)}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("avec un jeton confirmé : %d", w.Code)
	}
}
