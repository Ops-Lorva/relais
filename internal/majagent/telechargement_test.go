package majagent

import (
	"net/http"
	"testing"
)

// TestTelechargementNonCible : un boîtier ne télécharge que le paquet
// visé pour lui (version cible, son architecture) ; 404 sinon, 401 sans
// jeton.
func TestTelechargementNonCible(t *testing.T) {
	b := pret(t)
	arm64, armhf := Paquet{}, Paquet{}
	ps, err := Paquets(t.Context(), b.d)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		switch p.Arch {
		case "arm64":
			arm64 = p
		case "armhf":
			armhf = p
		}
	}
	if w := b.telecharger("", arm64.ID); w.Code != http.StatusUnauthorized {
		t.Errorf("sans jeton : %d", w.Code)
	}
	if w := b.telecharger("jeton-4", arm64.ID); w.Code != http.StatusNotFound {
		t.Errorf("avant le déploiement : %d", w.Code)
	}
	b.connecter(4)
	b.lancer("0.5.1")
	w := b.telecharger("jeton-4", arm64.ID)
	if w.Code != http.StatusOK || w.Body.String() != string(fauxDeb("0.5.1", "arm64")) {
		t.Fatalf("paquet visé : %d, %d octets", w.Code, w.Body.Len())
	}
	if w := b.telecharger("jeton-4", armhf.ID); w.Code != http.StatusNotFound {
		t.Errorf("autre architecture : %d", w.Code)
	}
	if w := b.telecharger("jeton-5", arm64.ID); w.Code != http.StatusNotFound {
		t.Errorf("boîtier non visé : %d", w.Code)
	}
	if w := b.telecharger("jeton-4", 999); w.Code != http.StatusNotFound {
		t.Errorf("paquet inconnu : %d", w.Code)
	}
	// Un paquet non signé n'est jamais servi.
	b.d.DB.Exec(`UPDATE signatures SET type = 'script' WHERE type = 'agent' AND objet_id = ?`, arm64.ID)
	if w := b.telecharger("jeton-4", arm64.ID); w.Code != http.StatusNotFound {
		t.Errorf("non signé : %d", w.Code)
	}
}
