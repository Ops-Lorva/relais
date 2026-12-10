package executions

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

const scriptDecouverte = 16 // box interface parameter

// decouverte adds to the bench a signed and published script whose iface
// parameter is an optional interface of the box.
func (b *banc) decouverte() {
	b.t.Helper()
	m := `nom: Découverte
version: "1.0.0"
public: technicien
besoin: [reseau]
parametres:
  - id: iface
    type: interface
    boitier: true
    libelle: Interfaces
    multiple: true
executable: run.sh
`
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, 'decouverte', 'Découverte', '1.0.0', 'technicien', 'reseau', ?, 'brouillon')`, []any{scriptDecouverte, m}},
		{`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', ?, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, ?, 100)`, []any{scriptDecouverte, strings.Repeat("a", 64)}},
		{`UPDATE boitiers SET reseau_json = ? WHERE id = 1`, []any{`{"profil":"dhcp","adresses":["192.0.2.10/24"],"passerelle":"192.0.2.1","voisin":null,
			"interfaces":[{"nom":"eth0","type":"ethernet","etat":"up","adresses":["192.0.2.10/24"]},{"nom":"wlan0","type":"wifi","etat":"down"}]}`}},
	} {
		if _, err := b.d.DB.Exec(q.sql, q.args...); err != nil {
			b.t.Fatal(err)
		}
	}
	b.publierTous(scriptDecouverte)
}

// TestInterfaceDuBoitierEnListe: the parameter is chosen among the
// interfaces reported by the box (name — addresses), "Toutes" for empty;
// an unknown interface is refused. Box offline or agent that does not
// report its interfaces: the free entry of before.
func TestInterfaceDuBoitierEnListe(t *testing.T) {
	b := nouveauBanc(t)
	b.decouverte()
	corps := obtenir(b.hub(bruno), "/devices/1/scripts/16").Body.String()
	for _, m := range []string{`<select class="sel" name="iface" multiple`, `<option value="">Toutes</option>`,
		`<option value="eth0">eth0 — 192.0.2.10/24</option>`, `<option value="wlan0">wlan0</option>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("formulaire sans %q", m)
		}
	}
	if strings.Contains(corps, `type="text" name="iface"`) {
		t.Error("saisie libre proposée avec la liste")
	}
	if w := poster(b.hub(bruno), "/devices/1/scripts/16", url.Values{"iface": {"eth9"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("interface inconnue : %d", w.Code)
	}
	b.lancer(bruno, 1, scriptDecouverte, url.Values{"iface": {"", "eth0"}})
	b.lancer(bruno, 1, scriptDecouverte, url.Values{"iface": {""}})
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 2 || l[0].Params["iface"] != "eth0" || l[1].Params["iface"] != "" {
		t.Fatalf("paramètres envoyés : %+v", l)
	}

	// Agent that does not report its interfaces, then box offline.
	b.d.DB.Exec(`UPDATE boitiers SET reseau_json = '{"profil":"dhcp","adresses":[]}' WHERE id = 1`)
	if corps := obtenir(b.hub(bruno), "/devices/1/scripts/16").Body.String(); !strings.Contains(corps, `type="text" name="iface"`) {
		t.Errorf("sans interfaces remontées : pas de saisie libre")
	}
	b.decouverteReseau()
	b.fa.Deconnecter(1)
	if corps := obtenir(b.hub(bruno), "/devices/1/scripts/16").Body.String(); !strings.Contains(corps, `type="text" name="iface"`) || strings.Contains(corps, "eth0 —") {
		t.Errorf("hors ligne : pas de saisie libre")
	}
}

// decouverteReseau resets box 1's interfaces.
func (b *banc) decouverteReseau() {
	b.d.DB.Exec(`UPDATE boitiers SET reseau_json = '{"profil":"dhcp","adresses":[],"interfaces":[{"nom":"eth0","type":"ethernet","etat":"up"}]}' WHERE id = 1`)
}
