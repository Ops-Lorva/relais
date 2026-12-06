package sources

import (
	"errors"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// TestErreursTraduites : les erreurs de synchronisation gardées en base
// (texte de l'import) s'affichent dans la langue de qui regarde ; le
// chemin qui préfixe une ligne et les lignes inconnues passent tels quels.
func TestErreursTraduites(t *testing.T) {
	m, err := manifeste.Lire([]byte("nom: Stockage\npublic: technicien\nexecutable: run.sh\nroles: [inventaire-stockage]\nfamilles: [cisco-ios]\n"))
	if err != nil {
		t.Fatal(err)
	}
	retire := m.RolesRetires()
	if retire == nil {
		t.Fatal("rôle retiré accepté")
	}
	texte := texteRefus(append(fautes("scripts/cisco/ios/stockage/relais.yaml", retire), fautes("scripts/x/relais.yaml", errors.New("nom : absent"))...))
	for _, c := range []struct{ langue, attendu string }{
		{"en", `scripts/cisco/ios/stockage/relais.yaml : roles: "inventaire-stockage" removed in 1.0.0, no screen uses it: remove it from the manifest` + "\nscripts/x/relais.yaml : nom : absent"},
		{"es", `scripts/cisco/ios/stockage/relais.yaml : roles: "inventaire-stockage" retirado en 1.0.0, ninguna pantalla lo usa: quítelo del manifiesto` + "\nscripts/x/relais.yaml : nom : absent"},
		{"fr", texte},
	} {
		if g := traduireErreur(c.langue, texte); g != c.attendu {
			t.Errorf("%s :\n%s\nattendu :\n%s", c.langue, g, c.attendu)
		}
	}
	if g := traduireErreur("en", errRevisionGitHub.Error()); g != "Unreadable GitHub revision" {
		t.Errorf("révision : %q", g)
	}
	if g := traduireErreur("es", errRevisionGitHub.Error()); g != "Revisión de GitHub ilegible" {
		t.Errorf("révision : %q", g)
	}
	if g := traduireErreur("fr", errRevisionGitHub.Error()); g != "Révision GitHub illisible" {
		t.Errorf("révision : %q", g)
	}
}

// TestPageErreurTraduite : la liste des sources passe l'erreur gardée
// par traduireErreur.
func TestPageErreurTraduite(t *testing.T) {
	d := apptest.Deps(t)
	id := officielle(t, d)
	if _, err := d.DB.Exec(`UPDATE sources SET erreur = ? WHERE id = ?`, errRevisionGitHub.Error(), id); err != nil {
		t.Fatal(err)
	}
	if corps := page(t, d)(admin(t, d), "GET", "/settings/sources", nil).Body.String(); !strings.Contains(corps, "Révision GitHub illisible") {
		t.Errorf("erreur non traduite :\n%s", corps)
	}
}
