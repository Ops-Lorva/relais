package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/pin"
	"github.com/Ops-Lorva/relais/internal/techniciens"
)

// TestPINAncienSixChiffres : un PIN de 6 chiffres posé avant la règle des
// 8 (E1 de l'audit v1) passe la migration 820 : le boîtier l'accepte
// toujours, le compte est invité à le changer, l'admin le voit dans la
// liste des utilisateurs ; un nouveau PIN de 6 chiffres reste refusé.
func TestPINAncienSixChiffres(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	h.demarrerTunnel(t)
	ctx := context.Background()
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	lea := creerTechnicien(t, h, admin, "Léa", site)
	var leaID int64
	if err := h.D.DB.QueryRow(`SELECT id FROM utilisateurs WHERE nom = 'Léa'`).Scan(&leaID); err != nil {
		t.Fatal(err)
	}

	// PIN de 6 chiffres scellé comme le hub le faisait avant la règle,
	// puis l'UPDATE de la migration 820 tel qu'il est livré.
	const ancien = "583920"
	kdf, err := pin.Nouveaux()
	if err != nil {
		t.Fatal(err)
	}
	e, err := pin.Empreinte(ancien, kdf)
	if err != nil {
		t.Fatal(err)
	}
	clair, _ := json.Marshal(struct {
		KDF       pin.Parametres `json:"kdf"`
		Empreinte []byte         `json:"empreinte"`
	}{kdf, e})
	scelle, err := h.D.Cles.Sceller(clair)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.D.DB.Exec(`UPDATE utilisateurs SET pin_empreinte = ?, pin_le = ?, pin_a_changer = 0 WHERE id = ?`, scelle, time.Now().Unix(), leaID); err != nil {
		t.Fatal(err)
	}
	identifiant, err := techniciens.Identifiant(ctx, h.D, leaID)
	if err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../store/migrations/820_pin_a_changer.sql")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(sql), "UPDATE utilisateurs")
	if i < 0 {
		t.Fatalf("UPDATE absent de la migration 820 :\n%s", sql)
	}
	if _, err := h.D.DB.Exec(string(sql[i:])); err != nil {
		t.Fatal(err)
	}

	// Le boîtier reçoit la liste et accepte le PIN de 6 chiffres.
	b := appairerParTunnel(t, h, codeAppairage(t, admin, "Relais-07", site))
	attendreAu(t, delaiEtape, "Léa dans la liste du boîtier", func() bool {
		for _, tech := range b.Techniciens.Liste() {
			if tech.Identifiant == identifiant {
				return true
			}
		}
		return false
	})
	mt, err := agent.EntrerTechnicien(b.Dossier, identifiant, ancien, "web", "192.0.2.40", time.Now())
	if err != nil || mt.Action != "entree" || mt.Nom != "Léa" {
		t.Fatalf("PIN de 6 chiffres d'avant la règle : %+v %v", mt, err)
	}

	// Invitation dans Mon compte › Accès terrain, signalement à l'admin.
	if r := exiger(t, "accès terrain", lea.get("/account/field"), http.StatusOK); !strings.Contains(r.Corps, "8 chiffres au moins") {
		t.Errorf("invitation à changer le PIN absente :\n%s", extrait(r.Corps))
	}
	if r := exiger(t, "utilisateurs", admin.get("/settings/users"), http.StatusOK); !strings.Contains(r.Corps, "PIN court") {
		t.Errorf("PIN court absent de la liste des utilisateurs :\n%s", extrait(r.Corps))
	}

	// Un nouveau PIN de 6 chiffres reste refusé ; un de 8 lève le signal.
	choix := url.Values{"pin": {"640271"}, "confirmation": {"640271"}, "elevation": {lea.elever()}}
	exiger(t, "nouveau PIN de 6 chiffres", lea.post("/profile/pin/choose", choix), http.StatusBadRequest)
	if court, _ := techniciens.PINAChanger(ctx, h.D, leaID); !court {
		t.Fatal("signal levé par un PIN refusé")
	}
	choix.Set("pin", "64027183")
	choix.Set("confirmation", "64027183")
	exiger(t, "PIN de 8 chiffres", lea.post("/profile/pin/choose", choix), http.StatusOK)
	if r := exiger(t, "utilisateurs", admin.get("/settings/users"), http.StatusOK); strings.Contains(r.Corps, "PIN court") {
		t.Error("PIN court encore signalé après un PIN de 8 chiffres")
	}
}
