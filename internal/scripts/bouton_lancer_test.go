package scripts

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestBoutonLancer: the sheet of a signed catalog script offers
// "Lancer sur" (choice of the box, then its terminal), to the admin as to
// the technician; not before signing, nor for a removed script.
func TestBoutonLancer(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	tech := ajouterUtilisateur(t, d, "Léa", "technicien")
	id, err := importer(t, d, archivePoE(t), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	chemin := "/scripts/" + strconv.FormatInt(id, 10)
	lien := `action="` + chemin + `/runs/new"`
	if strings.Contains(obtenir(d, chemin, admin).Body.String(), lien) {
		t.Error("« Lancer » sur un script non signé")
	}
	signerEtPublierEnBase(t, d, id)
	for _, u := range []string{"admin", "technicien"} {
		qui := admin
		if u == "technicien" {
			qui = tech
		}
		corps := obtenir(d, chemin, qui).Body.String()
		if !strings.Contains(corps, lien) || !strings.Contains(corps, `name="boitier"`) {
			t.Errorf("%s : « Lancer » absent", u)
		}
	}
	d.DB.Exec(`UPDATE scripts SET retire_le = 1 WHERE id = ?`, id)
	if strings.Contains(obtenir(d, chemin, admin).Body.String(), lien) {
		t.Error("« Lancer » sur un script retiré")
	}
}
