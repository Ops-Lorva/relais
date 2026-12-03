package reglages

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// idBoitier rend l'identifiant du boîtier nommé.
func idBoitier(t *testing.T, d *app.Deps, nom string) int64 {
	t.Helper()
	var id int64
	if err := d.DB.QueryRow(`SELECT id FROM boitiers WHERE nom = ?`, nom).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// actionsJournal rend les actions du journal, avec le boîtier visé (0 : aucun).
func actionsJournal(t *testing.T, d *app.Deps) map[string]int64 {
	t.Helper()
	rows, err := d.DB.Query(`SELECT action, IFNULL(boitier_id, 0) FROM journal`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	l := map[string]int64{}
	for rows.Next() {
		var a string
		var b int64
		rows.Scan(&a, &b)
		l[a] = b
	}
	return l
}

// TestWifiGestionGlobal : « Wi‑Fi de gestion » activé par défaut ; le
// couper pour tout le parc demande l'élévation, est journalisé et diffusé.
func TestWifiGestionGlobal(t *testing.T) {
	d, h, c := hubComplet(t)
	if courants(t, d).WifiDesactive {
		t.Fatal("Wi‑Fi coupé par défaut")
	}
	ajouterBoitier(t, d, "Relais-01", nil, 0)
	id := idBoitier(t, d, "Relais-01")
	d.Agents.(*apptest.FauxAgents).Connectes[id] = true
	avant := courants(t, d).Version

	if w := envoyer(h, "POST", "/settings/wifi/management", url.Values{"wifi_gestion": {"0"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if courants(t, d).WifiDesactive {
		t.Fatal("coupé sans élévation")
	}
	jeton := eleve(t, d, c)
	if w := envoyer(h, "POST", "/settings/wifi/management", url.Values{"wifi_gestion": {"peut-être"}, "elevation": {jeton}}, c); w.Code != http.StatusBadRequest {
		t.Fatalf("valeur inconnue : %d", w.Code)
	}
	if w := envoyer(h, "POST", "/settings/wifi/management", url.Values{"wifi_gestion": {"0"}, "elevation": {jeton}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("coupure : %d\n%s", w.Code, w.Body)
	}
	r := courants(t, d)
	if !r.WifiDesactive || r.Version != avant+1 {
		t.Fatalf("réglages %+v", r)
	}
	if l := reglagesEnvoyes(t, d, id); len(l) != 1 || !l[0].WifiDesactive || l[0].Version != r.Version {
		t.Fatalf("diffusion %+v", l)
	}
	if b, ok := actionsJournal(t, d)["settings.audit.wifi_disabled"]; !ok || b != 0 {
		t.Fatalf("journal %v", actionsJournal(t, d))
	}
	corps := envoyer(h, "GET", "/settings", nil, c).Body.String()
	if !strings.Contains(corps, `action="/settings/wifi/management" data-elevation`) || !strings.Contains(corps, `<option value="0" selected>`) {
		t.Errorf("page :\n%s", corps)
	}
	envoyer(h, "POST", "/settings/wifi/management", url.Values{"wifi_gestion": {"1"}, "elevation": {jeton}}, c)
	if courants(t, d).WifiDesactive {
		t.Fatal("non réactivé")
	}
	if _, ok := actionsJournal(t, d)["settings.audit.wifi_enabled"]; !ok {
		t.Fatalf("journal %v", actionsJournal(t, d))
	}
}

// TestWifiGestionBoitier : la surcharge du boîtier l'emporte sur le
// réglage global pour ce seul boîtier ; vide, il suit le global.
func TestWifiGestionBoitier(t *testing.T) {
	d, h, c := hubComplet(t)
	agents := d.Agents.(*apptest.FauxAgents)
	ajouterBoitier(t, d, "Relais-01", nil, 0)
	ajouterBoitier(t, d, "Relais-02", nil, 0)
	ajouterBoitier(t, d, "Relais-03", nil, 0)
	un, deux, trois := idBoitier(t, d, "Relais-01"), idBoitier(t, d, "Relais-02"), idBoitier(t, d, "Relais-03")
	d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = ?`, trois)
	agents.Connectes[un], agents.Connectes[deux], agents.Connectes[trois] = true, true, true
	chemin := "/devices/" + strconv.FormatInt(un, 10) + "/wifi"

	if w := envoyer(h, "POST", chemin, url.Values{"wifi_gestion": {"0"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	jeton := eleve(t, d, c)
	for _, v := range []string{"2", "oui"} {
		if w := envoyer(h, "POST", chemin, url.Values{"wifi_gestion": {v}, "elevation": {jeton}}, c); w.Code != http.StatusBadRequest {
			t.Fatalf("%q : %d", v, w.Code)
		}
	}
	if w := envoyer(h, "POST", "/devices/"+strconv.FormatInt(trois, 10)+"/wifi", url.Values{"wifi_gestion": {"0"}, "elevation": {jeton}}, c); w.Code != http.StatusNotFound {
		t.Fatalf("boîtier révoqué : %d", w.Code)
	}
	w := envoyer(h, "POST", chemin, url.Values{"wifi_gestion": {"0"}, "elevation": {jeton}}, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/"+strconv.FormatInt(un, 10)+"?tab=network" {
		t.Fatalf("surcharge : %d %q", w.Code, w.Header().Get("Location"))
	}
	version := courants(t, d).Version
	if l := reglagesEnvoyes(t, d, un); len(l) != 1 || !l[0].WifiDesactive || l[0].Version != version {
		t.Fatalf("Relais-01 : %+v", l)
	}
	if l := reglagesEnvoyes(t, d, deux); len(l) != 1 || l[0].WifiDesactive || l[0].Version != version {
		t.Fatalf("Relais-02 : %+v", l)
	}
	if l := reglagesEnvoyes(t, d, trois); len(l) != 0 {
		t.Fatalf("boîtier révoqué servi : %+v", l)
	}
	if b := actionsJournal(t, d)["settings.audit.device_wifi_disabled"]; b != un {
		t.Fatalf("journal %v", actionsJournal(t, d))
	}
	g, err := WifiBoitier(context.Background(), d, un)
	if err != nil || g.Surcharge != "0" || !g.GlobalActif || g.Actif() {
		t.Fatalf("%v %+v", err, g)
	}

	// À la connexion, chaque boîtier reçoit sa valeur.
	agents.Deconnecter(un)
	agents.Connecter(un)
	if l := reglagesEnvoyes(t, d, un); len(l) != 2 || !l[1].WifiDesactive {
		t.Fatalf("connexion : %+v", l)
	}
	// Global coupé, surcharge activée : le boîtier garde son Wi‑Fi.
	envoyer(h, "POST", chemin, url.Values{"wifi_gestion": {"1"}, "elevation": {jeton}}, c)
	envoyer(h, "POST", "/settings/wifi/management", url.Values{"wifi_gestion": {"0"}, "elevation": {jeton}}, c)
	if l := reglagesEnvoyes(t, d, un); l[len(l)-1].WifiDesactive {
		t.Fatalf("surcharge activée ignorée : %+v", l[len(l)-1])
	}
	if l := reglagesEnvoyes(t, d, deux); !l[len(l)-1].WifiDesactive {
		t.Fatalf("global ignoré : %+v", l[len(l)-1])
	}
	// Vide : suit le global.
	envoyer(h, "POST", chemin, url.Values{"wifi_gestion": {""}, "elevation": {jeton}}, c)
	if l := reglagesEnvoyes(t, d, un); !l[len(l)-1].WifiDesactive {
		t.Fatalf("retour au global : %+v", l[len(l)-1])
	}
	if _, ok := actionsJournal(t, d)["settings.audit.device_wifi_global"]; !ok {
		t.Fatalf("journal %v", actionsJournal(t, d))
	}
	// Un technicien ne change rien.
	if w := poster(mux(t, d), chemin, url.Values{"wifi_gestion": {"1"}}, tech); w.Code != http.StatusForbidden {
		t.Fatalf("technicien : %d", w.Code)
	}
}

// TestWifiDesactiveRemonte : l'état coupé remonté par le boîtier est noté
// et affiché dans le tableau d'application.
func TestWifiDesactiveRemonte(t *testing.T) {
	d, mux := hub(t)
	ajouterBoitier(t, d, "Relais-01", nil, 0)
	id := idBoitier(t, d, "Relais-01")
	if err := NoterEtat(context.Background(), d, id, agentproto.Etat{Wifi: &agentproto.EtatWifi{SSID: "Relais", Source: "hub", Desactive: true}}); err != nil {
		t.Fatal(err)
	}
	g, err := WifiBoitier(context.Background(), d, id)
	if err != nil || !g.Coupe {
		t.Fatalf("%v %+v", err, g)
	}
	if corps := lirePage(mux, admin).Body.String(); !strings.Contains(corps, "Wi‑Fi de gestion désactivé") {
		t.Errorf("page :\n%s", corps)
	}
	NoterEtat(context.Background(), d, id, agentproto.Etat{Wifi: &agentproto.EtatWifi{SSID: "Relais", Source: "hub", Actif: true}})
	if g, _ := WifiBoitier(context.Background(), d, id); g.Coupe || g.SSID != "Relais" {
		t.Fatalf("%+v", g)
	}
}

func mux(t *testing.T, d *app.Deps) *http.ServeMux {
	t.Helper()
	m := http.NewServeMux()
	Register(m, d)
	return m
}
