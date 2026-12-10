package profils

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// captureLog returns what the package logs during the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &b
}

func TestLiteBoxGetsNoProfiles(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	nord := creerSite(t, d, "Nord")
	Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Nord-atelier", "192.0.2.10"), "hub")
	full := creerBoitier(t, d, "Relais-01", &nord)
	lite := creerBoitier(t, d, "Unifi-01", &nord)
	agents.SetLite(lite, agentproto.CapShell, agentproto.CapTCP)
	logs := captureLog(t)

	s := nouveauService(d)
	s.brancher()
	agents.Connecter(full)
	agents.Connecter(lite)
	s.tour(ctx)
	Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Nord-bureau", "192.0.2.20"), "hub")
	if len(listesEnvoyees(t, d, full)) == 0 {
		t.Fatal("the full box got no list")
	}
	if n := len(envois(t, d, lite, agentproto.TProfils)); n != 0 {
		t.Fatalf("%d lists sent to the lite box", n)
	}
	if strings.Contains(logs.String(), "profils:") {
		t.Fatalf("errors logged for the lite box:\n%s", logs)
	}
	if err := Activer(ctx, d, acteur(ada), lite, "Nord-atelier"); err != ErrLite {
		t.Fatalf("Activer on a lite box = %v", err)
	}
}

// TestLiteRoutesRefused: every Network route of a lite box answers 409,
// even called directly.
func TestLiteRoutesRefused(t *testing.T) {
	d, mux, _, _, boitier, ada, _ := bancPages(t)
	d.Agents.(*apptest.FauxAgents).SetLite(boitier)
	d.Agents.(*apptest.FauxAgents).Connecter(boitier)
	base := "/devices/" + strconv.FormatInt(boitier, 10)
	for _, c := range []struct{ methode, chemin string }{
		{"GET", base + "/network"},
		{"GET", base + "/network/profiles/new"},
		{"POST", base + "/profiles"},
		{"POST", base + "/profiles/1/retire"},
		{"POST", base + "/profiles/activate"},
		{"POST", base + "/profiles/planned"},
	} {
		w := requete(mux, ada, c.methode, c.chemin, url.Values{"nom": {"Atelier"}, "ancien": {"0"}})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "lite") {
			t.Errorf("%s %s: %d", c.methode, c.chemin, w.Code)
		}
	}
	if n := len(envois(t, d, boitier, agentproto.TProfilActiver)); n != 0 {
		t.Fatalf("%d activations sent", n)
	}
	var prevu string
	d.DB.QueryRow(`SELECT IFNULL(profil_prevu, '') FROM boitiers WHERE id = ?`, boitier).Scan(&prevu)
	if prevu != "" {
		t.Fatalf("planned profile set on a lite box: %q", prevu)
	}
}
