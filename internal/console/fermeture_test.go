package console

import (
	"encoding/json"
	"testing"

	"github.com/Ops-Lorva/relais/internal/acces"
)

var _ acces.Fermeur = (*Salles)(nil)

// TestFermerUtilisateur : la console et le shell de l'utilisateur visé
// sont fermés, avec la raison traduite ; la console partagée continue
// pour les autres.
func TestFermerUtilisateur(t *testing.T) {
	b := nouveauBanc(t)
	cLea := b.rejoindre(t, lea)
	attendre(t, cLea, etat("Léa", true, 0))
	cMarc := b.rejoindre(t, marc)
	attendre(t, cMarc, etat("Léa", false, 1))
	sLea, err := b.salles.Rejoindre(Cible{BoitierID: 1, Boitier: "Relais-01", Type: "shell"}, lea, "en", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, sLea, etat("Léa", true, 0))
	shell, _ := b.shell(0)

	if n := b.salles.FermerUtilisateur(lea.ID, func(int64) bool { return true }); n != 0 {
		t.Fatalf("garder tout : %d fermetures", n)
	}
	if n := b.salles.FermerUtilisateur(marc.ID, func(id int64) bool { return id != 2 }); n != 0 {
		t.Fatalf("autre boîtier : %d fermetures", n)
	}
	if n := b.salles.FermerUtilisateur(lea.ID, func(id int64) bool { return id != 1 }); n != 2 {
		t.Fatalf("%d fermetures", n)
	}
	for c, raison := range map[*Client]string{cLea: "Accès au boîtier retiré", sLea: "Access to the device withdrawn"} {
		e := attendre(t, c, texte("fin"))
		var m etatJSON
		json.Unmarshal(e.Donnees, &m)
		if m.Raison != raison {
			t.Errorf("raison %q", m.Raison)
		}
		attendreQue(t, func() bool {
			select {
			case _, ouvert := <-c.Sortie():
				return !ouvert
			default:
				return false
			}
		})
	}
	attendreQue(t, shell.Ferme)
	attendre(t, cMarc, etat("", false, 1))
	if b.flux.Ferme() {
		t.Fatal("console de Marc fermée")
	}
	b.flux.sortie.Write([]byte("SW-CLINIQUE#"))
	attendre(t, cMarc, sortieContient("SW-CLINIQUE#"))
	var shellsOuverts int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE type = 'shell' AND fin IS NULL`).Scan(&shellsOuverts)
	if shellsOuverts != 0 {
		t.Fatal("session shell non close")
	}
	cMarc.Quitter()
}
