package integration

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// TestEtatBoitierEnregistre : l'état remonté par l'agent (réglages
// appliqués, Wi‑Fi, profil) est tenu par le hub ; le « prêt à partir » ne
// réclame plus les réglages une fois ceux-ci appliqués.
func TestEtatBoitierEnregistre(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Est")
	r := exiger(t, "code d'appairage", admin.post("/devices/new", url.Values{
		"nom": {"Relais-07"}, "site_id": {strconv.FormatInt(site, 10)},
	}), http.StatusOK)
	_, pub, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), h.URL, true, agentproto.DemandeAppairage{
		Code: codeAffiche(t, r.Corps), NomHote: "relais-07", CleWGPublique: pub, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		t.Fatalf("appairage : %v", err)
	}
	ctx, annuler := context.WithCancel(context.Background())
	defer annuler()
	profils.Demarrer(ctx, h.D) // comme relais-hub
	courants, err := reglages.Courants(context.Background(), h.D)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	etat := agentproto.Etat{}
	changements := make(chan struct{}, 1)
	c := &agentclient.Client{
		URLAgent: rep.URLAgent,
		Jeton:    rep.JetonAgent,
		Bonjour: func() agentproto.Bonjour {
			return agentproto.Bonjour{VersionProto: agentproto.VersionProto, VersionAgent: "test", NomHote: "relais-07"}
		},
		Etat: func() agentproto.Etat {
			mu.Lock()
			defer mu.Unlock()
			return etat
		},
		Changements: changements,
		Log:         log.New(journalTest{t}, "agent: ", 0),
	}
	go c.Executer(ctx)
	attendre(t, "Relais-07 en ligne", func() bool { return h.P.EnLigne(rep.BoitierID) })

	manqueReglages := func() bool {
		manque, err := profils.PretAPartir(context.Background(), h.D, rep.BoitierID)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(manque, profils.ManqueReglages)
	}
	if !manqueReglages() {
		t.Fatal("réglages déjà comptés appliqués")
	}

	mu.Lock()
	etat = agentproto.Etat{
		Reglages: &agentproto.EtatReglages{Version: courants.Version, Applique: true},
		Wifi:     &agentproto.EtatWifi{SSID: "Relais-07", Source: "hub", Actif: true},
		Profil:   &agentproto.ProfilEtat{Nom: "Bureau", Etat: "actif", Depuis: 1700000000},
	}
	mu.Unlock()
	changements <- struct{}{}

	type ligne struct {
		appliques            int64
		erreur, ssid, source sql.NullString
		profil, etatProfil   sql.NullString
	}
	lire := func() ligne {
		var l ligne
		if err := h.D.DB.QueryRow(`SELECT reglages_appliques, reglages_erreur, wifi_ssid, wifi_source, profil_actif, profil_etat
			FROM boitiers WHERE id = ?`, rep.BoitierID).Scan(&l.appliques, &l.erreur, &l.ssid, &l.source, &l.profil, &l.etatProfil); err != nil {
			t.Fatal(err)
		}
		return l
	}
	attendre(t, "état enregistré", func() bool { return lire().ssid.String == "Relais-07" })
	l := lire()
	if l.appliques != courants.Version || l.erreur.Valid || l.source.String != "hub" {
		t.Errorf("réglages/Wi‑Fi : %+v", l)
	}
	if l.profil.String != "Bureau" || l.etatProfil.String != "actif" {
		t.Errorf("profil : %+v", l)
	}
	if manqueReglages() {
		t.Error("prêt à partir réclame encore les réglages")
	}
}
