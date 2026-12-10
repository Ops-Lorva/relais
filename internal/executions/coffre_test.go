package executions

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// TestCoffreVersAdresseLibre (red team J5, high): a technician does not
// carry a vault credential to an entered address; they can enter the
// credential by hand there. The admin keeps the vault everywhere; to a
// declared device, the technician too.
func TestCoffreVersAdresseLibre(t *testing.T) {
	b := nouveauBanc(t)
	g := b.identifiant("acces-nord", "site", 1, nil, nil, "acces-nord", "MotDePasseDuCoffre")
	w := poster(b.hub(lea), "/devices/1/scripts/11", url.Values{"acces": {fmt.Sprint(g)}, "_connexion__libre": {"telnet:127.0.0.1"}})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("coffre vers une adresse saisie : %d", w.Code)
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 || len(b.journal("journal.credential_used")) != 0 {
		t.Fatalf("identifiant du coffre parti vers une adresse saisie : %+v", l)
	}

	// Manual entry to the free address: allowed.
	if corps := obtenir(b.hub(lea), "/devices/1/scripts/11").Body.String(); !strings.Contains(corps, `name="acces__user"`) || !strings.Contains(corps, `name="acces__pass"`) {
		t.Errorf("formulaire sans saisie manuelle de l'identifiant")
	}
	b.lancer(lea, 1, scriptSauvegard, url.Values{"acces__user": {"alice"}, "acces__pass": {"pw"}, "_connexion__libre": {"telnet:127.0.0.1"}})
	// Vault to the declared device: allowed.
	b.lancer(lea, 1, scriptSauvegard, url.Values{"acces": {fmt.Sprint(g)}, "_connexion": {"ssh:192.0.2.2"}})
	// Admin: vault to an entered address.
	b.lancer(bruno, 1, scriptSauvegard, url.Values{"acces": {fmt.Sprint(g)}, "_connexion__libre": {"telnet:127.0.0.1"}})

	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 3 {
		t.Fatalf("lancements %+v", l)
	}
	if s := l[0].Secrets; s["RELAIS_ACCES_USER"] != "alice" || s["RELAIS_ACCES_PASS"] != "pw" || len(s) != 2 || l[0].Connexion != "telnet:127.0.0.1" {
		t.Errorf("saisie manuelle : %v %q", s, l[0].Connexion)
	}
	for _, x := range l[1:] {
		if x.Secrets["RELAIS_ACCES_PASS"] != "MotDePasseDuCoffre" {
			t.Errorf("coffre non transmis : %+v", x)
		}
	}
	if j := b.journal("journal.credential_used"); len(j) != 2 {
		t.Errorf("journal de l'identifiant %q", j)
	}
}

// TestPreparerRefuseLeCoffre: preparer rechecks the rule itself, even if
// the fields do not carry it.
func TestPreparerRefuseLeCoffre(t *testing.T) {
	b := nouveauBanc(t)
	g := b.identifiant("acces-nord", "site", 1, nil, nil, "acces-nord", "MotDePasseDuCoffre")
	s, err := lireScript(context.Background(), b.d, scriptSauvegard)
	if err != nil {
		t.Fatal(err)
	}
	bt, err := (&hub{d: b.d}).lireBoitier(context.Background(), lea, 1)
	if err != nil {
		t.Fatal(err)
	}
	champs := formulaire.Construire(s.m, formulaire.Contexte{Identifiants: []formulaire.Option{{Valeur: fmt.Sprint(g)}}, CoffrePartout: true})
	ok := map[string]string{"acces": fmt.Sprint(g), formulaire.ChampConnexion: "telnet:127.0.0.1"}
	if p, rf := (&hub{d: b.d}).preparer(context.Background(), lea, bt, s, champs, ok, nil); rf == nil {
		t.Fatalf("coffre accepté vers une adresse libre : %+v", p.lancer.Secrets)
	}
	ok[formulaire.ChampConnexion] = "ssh:192.0.2.2"
	if _, rf := (&hub{d: b.d}).preparer(context.Background(), lea, bt, s, champs, ok, nil); rf != nil {
		t.Fatalf("coffre refusé vers l'équipement déclaré : %+v", rf)
	}
}

// TestCoffreSansConnexion (red team J5): a script that takes a credential
// without a connection field (need aucun or reseau) chooses by itself
// where to send it; except for the admin, the vault is refused, only
// manual entry remains.
func TestCoffreSansConnexion(t *testing.T) {
	b := nouveauBanc(t)
	g := b.identifiant("acces-nord", "site", 1, nil, nil, "acces-nord", "MotDePasseDuCoffre")
	s, err := lireScript(context.Background(), b.d, scriptSauvegard)
	if err != nil {
		t.Fatal(err)
	}
	if s.m, err = manifeste.Lire([]byte("nom: x\ndescription: x\nversion: 1.0.0\npublic: technicien\nbesoin: [reseau]\nexecutable: run.sh\nparametres:\n  - id: acces\n    type: identifiant\n    requis: true\n")); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*app.Utilisateur{lea, bruno} {
		bt, err := (&hub{d: b.d}).lireBoitier(context.Background(), u, 1)
		if err != nil {
			t.Fatal(err)
		}
		// The fields do not carry the rule: preparer rechecks it.
		champs := formulaire.Construire(s.m, formulaire.Contexte{Identifiants: []formulaire.Option{{Valeur: fmt.Sprint(g)}}, CoffrePartout: true})
		p, rf := (&hub{d: b.d}).preparer(context.Background(), u, bt, s, champs, map[string]string{"acces": fmt.Sprint(g)}, nil)
		if u == lea && rf == nil {
			t.Fatalf("coffre accepté sans connexion : %+v", p.lancer.Secrets)
		}
		if u == bruno && rf != nil {
			t.Fatalf("admin : coffre refusé sans connexion : %+v", rf)
		}
	}
}
