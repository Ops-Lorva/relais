package reglages

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

// hubComplet monte les routes derrière le middleware d'authentification et
// ouvre une session d'admin (TOTP, sans passkey) ; rend son cookie.
func hubComplet(t *testing.T) (*app.Deps, http.Handler, *http.Cookie) {
	t.Helper()
	d, mux := hub(t)
	jeton := store.HashJeton("session-bruno")
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
		store.HashJeton(jeton), admin.ID, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return d, auth.Middleware(d, mux), &http.Cookie{Name: "relais_session", Value: jeton}
}

// eleve rend un jeton d'élévation valide pour la session du cookie.
func eleve(t *testing.T, d *app.Deps, c *http.Cookie) string {
	t.Helper()
	jeton := store.HashJeton("elevation-" + c.Value)
	if _, err := d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return jeton
}

func envoyer(h http.Handler, methode, chemin string, f url.Values, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(methode, chemin, strings.NewReader(f.Encode()))
	if f != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

var mdpAffiche = regexp.MustCompile(`<code data-wifi-mdp>([^<]+)</code>`)

func TestRotationWifi(t *testing.T) {
	d, h, c := hubComplet(t)
	connecterBoitier(t, d, 3)
	avant := courants(t, d)

	// Sans élévation : refusé, rien ne change.
	if w := envoyer(h, "POST", "/settings/wifi/rotate", url.Values{"confirm": {"1"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	jeton := eleve(t, d, c)
	// Sans confirmation : refusé.
	if w := envoyer(h, "POST", "/settings/wifi/rotate", url.Values{"elevation": {jeton}}, c); w.Code != http.StatusBadRequest {
		t.Fatalf("sans confirmation : %d", w.Code)
	}
	if courants(t, d).Version != avant.Version {
		t.Fatal("réglages changés sans élévation ou sans confirmation")
	}

	w := envoyer(h, "POST", "/settings/wifi/rotate", url.Values{"elevation": {jeton}, "confirm": {"1"}}, c)
	if w.Code != http.StatusOK {
		t.Fatalf("rotation : %d\n%s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	r := courants(t, d)
	m := mdpAffiche.FindStringSubmatch(w.Body.String())
	if m == nil || m[1] != r.WifiMotDePasse {
		t.Fatalf("mot de passe affiché %v, en base %q", m, r.WifiMotDePasse)
	}
	if !regexp.MustCompile(`^[A-HJ-NP-Za-km-z2-9]{16}$`).MatchString(r.WifiMotDePasse) || r.Version != avant.Version+1 || r.WifiNom != avant.WifiNom {
		t.Fatalf("réglages : %+v", r)
	}
	if l := reglagesEnvoyes(t, d, 3); len(l) != 1 || l[0].WifiMotDePasse != r.WifiMotDePasse {
		t.Errorf("diffusion : %+v", l)
	}
	// Affiché une fois : la page suivante ne le montre plus.
	if strings.Contains(envoyer(h, "GET", "/settings/devices", nil, c).Body.String(), r.WifiMotDePasse) {
		t.Error("mot de passe encore affiché")
	}
	rows, err := d.DB.Query(`SELECT action, detail FROM journal`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	journalise := false
	for rows.Next() {
		var action, detail string
		rows.Scan(&action, &detail)
		if strings.Contains(detail, r.WifiMotDePasse) {
			t.Errorf("mot de passe au journal : %s %s", action, detail)
		}
		journalise = journalise || action == "settings.audit.wifi_password_changed"
	}
	if !journalise {
		t.Error("rotation non journalisée")
	}
	// Une seconde rotation tire un autre mot de passe.
	envoyer(h, "POST", "/settings/wifi/rotate", url.Values{"elevation": {jeton}, "confirm": {"1"}}, c)
	if courants(t, d).WifiMotDePasse == r.WifiMotDePasse {
		t.Error("mot de passe identique")
	}
}

func TestEtatApplication(t *testing.T) {
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'admin@exemple.test', 'Bruno', 'admin', 'x', 0)`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, d)
	version := courants(t, d).Version
	for _, b := range []struct {
		nom  string
		recu int64
	}{{"Relais-01", version}, {"Relais-02", version}, {"Relais-03", 0}, {"Relais-04", version}, {"Relais-05", version}} {
		ajouterBoitier(t, d, b.nom, nil, b.recu)
	}
	ids := map[string]int64{}
	rows, _ := d.DB.Query(`SELECT id, nom FROM boitiers`)
	for rows.Next() {
		var id int64
		var nom string
		rows.Scan(&id, &nom)
		ids[nom] = id
	}
	rows.Close()

	agents.RecevoirEtat(ids["Relais-01"], agentproto.Etat{
		Reglages: &agentproto.EtatReglages{Version: version, Applique: true},
		Wifi:     &agentproto.EtatWifi{SSID: "Relais", Source: "hub", Actif: true},
	})
	agents.RecevoirEtat(ids["Relais-02"], agentproto.Etat{Reglages: &agentproto.EtatReglages{Version: version, Erreur: "nft : règle refusée"}})
	// NTP absent : un avertissement, les réglages sont appliqués. Relais-05
	// est un agent 0.7, qui le remonte comme erreur.
	agents.RecevoirEtat(ids["Relais-04"], agentproto.Etat{Reglages: &agentproto.EtatReglages{Version: version, Applique: true, Avertissement: agentproto.AvertissementNTPAbsent}})
	agents.RecevoirEtat(ids["Relais-05"], agentproto.Etat{Reglages: &agentproto.EtatReglages{Version: version, Applique: true, Erreur: "NTP : service absent"}})
	var appliques int64
	var erreur, avertissement *string
	for _, nom := range []string{"Relais-04", "Relais-05"} {
		d.DB.QueryRow(`SELECT reglages_appliques, reglages_erreur, reglages_avertissement FROM boitiers WHERE id = ?`, ids[nom]).Scan(&appliques, &erreur, &avertissement)
		if appliques != version || erreur != nil || avertissement == nil || *avertissement != agentproto.AvertissementNTPAbsent {
			t.Errorf("%s : %d %v %v", nom, appliques, erreur, avertissement)
		}
	}
	d.DB.QueryRow(`SELECT reglages_appliques, reglages_erreur FROM boitiers WHERE id = ?`, ids["Relais-01"]).Scan(&appliques, &erreur)
	if appliques != version || erreur != nil {
		t.Errorf("Relais-01 : %d %v", appliques, erreur)
	}
	d.DB.QueryRow(`SELECT reglages_appliques, reglages_erreur FROM boitiers WHERE id = ?`, ids["Relais-02"]).Scan(&appliques, &erreur)
	if appliques != 0 || erreur == nil || *erreur != "nft : règle refusée" {
		t.Errorf("Relais-02 : %d %v", appliques, erreur)
	}
	// Un état sans bloc réglages ne remet rien à zéro.
	agents.RecevoirEtat(ids["Relais-01"], agentproto.Etat{})
	d.DB.QueryRow(`SELECT reglages_appliques FROM boitiers WHERE id = ?`, ids["Relais-01"]).Scan(&appliques)
	if appliques != version {
		t.Errorf("état partiel : %d", appliques)
	}

	l, err := lignesApplication(context.Background(), d, version)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 5 || !l[3].Appliquee || l[3].Avertissement != agentproto.AvertissementNTPAbsent || l[0].Avertissement != "" {
		t.Fatalf("lignes : %+v", l)
	}
	l = l[:3]
	if len(l) != 3 || l[0].Nom != "Relais-01" || !l[0].Appliquee || l[0].Wifi != "Relais" ||
		l[1].Appliquee || l[1].Erreur != "nft : règle refusée" || l[2].Appliquee || l[2].Recue != 0 {
		t.Fatalf("lignes : %+v", l)
	}
	// L'état par boîtier est affiché dans la carte Agent (paquet majagent).
	m, err := EtatsReglages(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	if !m[ids["Relais-01"]].Appliquee || m[ids["Relais-02"]].Erreur != "nft : règle refusée" || m[ids["Relais-03"]].Recue != 0 || len(m) != 5 ||
		!m[ids["Relais-05"]].Appliquee || m[ids["Relais-05"]].Avertissement != agentproto.AvertissementNTPAbsent {
		t.Fatalf("états : %+v", m)
	}
	_ = mux
}
