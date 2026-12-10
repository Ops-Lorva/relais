package reglages

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestLiteBoxGetsNoSettings: neither at its connection nor in a broadcast,
// without an error logged, and it never counts as lagging behind.
func TestLiteBoxGetsNoSettings(t *testing.T) {
	d, h, c := hubComplet(t)
	agents := d.Agents.(*apptest.FauxAgents)
	ajouterBoitier(t, d, "Relais-01", nil, 0)
	ajouterBoitier(t, d, "Unifi-01", nil, 0)
	full, lite := idBoitier(t, d, "Relais-01"), idBoitier(t, d, "Unifi-01")
	d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = ?`, lite)
	agents.SetLite(lite, agentproto.CapShell, agentproto.CapTCP)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	agents.Connecter(full)
	agents.Connecter(lite)
	if err := diffuser(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if n := len(reglagesEnvoyes(t, d, full)); n != 2 {
		t.Fatalf("%d settings sent to the full box", n)
	}
	if l := reglagesEnvoyes(t, d, lite); len(l) != 0 {
		t.Fatalf("settings sent to the lite box: %+v", l)
	}
	if strings.Contains(logs.String(), "reglages:") {
		t.Fatalf("errors logged for the lite box:\n%s", logs.String())
	}

	d.DB.Exec(`UPDATE boitiers SET reglages_version = ?, reglages_appliques = ? WHERE id = ?`, courants(t, d).Version, courants(t, d).Version, full)
	n, retard, err := application(context.Background(), d, courants(t, d).Version)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || slices.Contains(retard, "Unifi-01") {
		t.Fatalf("application = %d, lagging %v", n, retard)
	}
	if corps := envoyer(h, "GET", "/settings/devices", nil, c).Body.String(); strings.Contains(corps, "Unifi-01") {
		t.Error("the lite box is listed in the settings' application")
	}
}

func TestLiteDeviceWifiRefused(t *testing.T) {
	d, h, c := hubComplet(t)
	ajouterBoitier(t, d, "Unifi-01", nil, 0)
	lite := idBoitier(t, d, "Unifi-01")
	d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = ?`, lite)
	d.Agents.(*apptest.FauxAgents).SetLite(lite)
	d.Agents.(*apptest.FauxAgents).Connecter(lite)
	avant := courants(t, d).Version
	jeton := eleve(t, d, c)
	w := envoyer(h, "POST", "/devices/"+strconv.FormatInt(lite, 10)+"/wifi", url.Values{"wifi_gestion": {"0"}, "elevation": {jeton}}, c)
	if w.Code != http.StatusConflict {
		t.Fatalf("POST wifi on a lite box: %d", w.Code)
	}
	var g any
	d.DB.QueryRow(`SELECT wifi_gestion FROM boitiers WHERE id = ?`, lite).Scan(&g)
	if g != nil || courants(t, d).Version != avant {
		t.Fatalf("override %v, version %d → %d", g, avant, courants(t, d).Version)
	}
}
