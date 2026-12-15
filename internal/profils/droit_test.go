package profils

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/Ops-Lorva/relais/internal/droits"
)

// TestOngletReseauSansDroit: without reseau.profil, the Network tab and
// its profile pages answer 403 by direct address.
func TestOngletReseauSansDroit(t *testing.T) {
	_, mux, _, _, boitier, _, nina := bancPages(t)
	sans := *nina
	sans.Droits = droits.Technicien()
	delete(sans.Droits, droits.ReseauProfil)
	base := "/devices/" + strconv.FormatInt(boitier, 10)
	for _, chemin := range []string{base + "/network", base + "/network/profiles/new"} {
		if code := requete(mux, &sans, "GET", chemin, nil).Code; code != http.StatusForbidden {
			t.Errorf("%s: %d", chemin, code)
		}
		if code := requete(mux, nina, "GET", chemin, nil).Code; code != http.StatusOK {
			t.Errorf("%s with the right: %d", chemin, code)
		}
	}
}
