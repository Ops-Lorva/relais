package integration

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestRevocationDeprovisionne : l'admin révoque un boîtier en ligne ; le
// hub lui refuse ensuite son jeton par 401 {"erreur":"revoque"}, l'agent
// renomme agent.json en .revoque-* et repasse en attente d'appairage.
func TestRevocationDeprovisionne(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	r := exiger(t, "code d'appairage", admin.post("/devices/new", url.Values{
		"nom": {"Relais-06"}, "site_id": {strconv.FormatInt(site, 10)},
	}), http.StatusOK)
	_, pub, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), h.URL, true, agentproto.DemandeAppairage{
		Code: codeAffiche(t, r.Corps), NomHote: "relais-06", CleWGPublique: pub, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		t.Fatalf("appairage : %v", err)
	}
	chemin := filepath.Join(t.TempDir(), "agent.json")
	if err := agentclient.EcrireEtat(chemin, agentclient.EtatLocal{
		BoitierID: rep.BoitierID, Nom: rep.Nom, URLAgent: rep.URLAgent, Jeton: rep.JetonAgent,
	}); err != nil {
		t.Fatal(err)
	}

	c := &agentclient.Client{
		URLAgent:   rep.URLAgent,
		Jeton:      rep.JetonAgent,
		CheminEtat: chemin,
		Bonjour: func() agentproto.Bonjour {
			return agentproto.Bonjour{VersionProto: agentproto.VersionProto, VersionAgent: "test", NomHote: "relais-06"}
		},
		Etat: func() agentproto.Etat { return agentproto.Etat{} },
		Log:  log.New(journalTest{t}, "agent: ", 0),
	}
	ctx, annuler := context.WithCancel(context.Background())
	defer annuler()
	fini := make(chan error, 1)
	go func() { fini <- c.Executer(ctx) }()
	attendre(t, "Relais-06 en ligne", func() bool { return h.P.EnLigne(rep.BoitierID) })

	exiger(t, "révocation", admin.post(fmt.Sprintf("/devices/%d/revoke", rep.BoitierID), url.Values{"confirm": {"1"}}), http.StatusSeeOther)
	select {
	case err := <-fini:
		if !errors.Is(err, agentclient.ErrRevoque) {
			t.Fatalf("Executer rend %v, ErrRevoque attendue", err)
		}
	case <-time.After(echeance(t)):
		t.Fatal("l'agent ne voit pas sa révocation")
	}
	if l, _ := filepath.Glob(chemin + ".revoque-*"); len(l) != 1 {
		t.Errorf("agent.json renommé : %v", l)
	}
	// Ce que lit le service pour se remettre en attente d'appairage.
	if _, ok, err := agentclient.LireEtat(chemin); ok || err != nil {
		t.Errorf("état local encore lu : ok=%v err=%v", ok, err)
	}
}
