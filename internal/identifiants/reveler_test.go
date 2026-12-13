package identifiants

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

// reveler posts the reveal request (elevation token in a header, like
// RelaisElevation.fetch) and returns the response.
func reveler(h http.Handler, chemin, jeton string, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", chemin, nil)
	r.Header.Set("Accept", "application/json")
	if jeton != "" {
		r.Header.Set("X-Relais-Elevation", jeton)
	}
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestRevelerValeurs: any user who sees the site reveals the values,
// under elevation, by POST; no-store response, logged without a value. A
// technician without access to the site gets 404; the GET pages never
// carry a value.
func TestRevelerValeurs(t *testing.T) {
	d, h, c := hub(t)
	// Sophie sees site 1 through a site group, not directly.
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (6, 'sophie@exemple.fr', 'Sophie', 'technicien', 0, 'x', 0)`,
		`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (1, 'Nord', 0)`,
		`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 1, 0)`,
		`INSERT INTO utilisateur_groupes (utilisateur_id, groupe_id, accorde_le) VALUES (6, 1, 0)`,
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES ('` + store.HashJeton("session-6") + `', 6, 0, ` + strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + `, 'ok', 'totp')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	c[6] = &http.Cookie{Name: "relais_session", Value: "session-6"}
	v := complet()
	v[agentproto.ChampCleSSH] = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXk\n-----END OPENSSH PRIVATE KEY-----\n"
	v[agentproto.ChampSNMP] = "communaute-nord"
	id := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, v)
	fiche := "/sites/1/credentials/" + strconv.FormatInt(id, 10)
	chemin := fiche + "/reveal"

	jetons := map[int64]string{}
	for _, u := range []int64{admin.ID, marcNord.ID, 6} {
		jetons[u] = eleve(t, d, c[u])
		w := reveler(h, chemin, jetons[u], c[u])
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("utilisateur %d : %d %q %q\n%s", u, w.Code, w.Header().Get("Cache-Control"), w.Header().Get("Content-Type"), w.Body)
		}
		var rep struct{ Valeurs map[string]string }
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		attendu := map[string]string{"utilisateur": "admin", "mdp": mdpEssai, "enable": enableEssai, "cle_ssh": v[agentproto.ChampCleSSH], "snmp": "communaute-nord"}
		for k, val := range attendu {
			if rep.Valeurs[k] != val {
				t.Errorf("utilisateur %d : %s = %q, attendu %q", u, k, rep.Valeurs[k], val)
			}
		}
	}
	// Log: who, which credential, which site; never a value.
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_revealed' AND detail = 'Switchs Nord · Clinique Nord'`); n != 3 {
		t.Errorf("journal : %d révélation(s)", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE detail LIKE ? OR detail LIKE ? OR detail LIKE '%communaute%'`, "%"+mdpEssai+"%", "%"+enableEssai+"%"); n != 0 {
		t.Errorf("valeur dans le journal")
	}

	// Without elevation: refused, nothing logged.
	avant := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_revealed'`)
	if w := reveler(h, chemin, "", c[marcNord.ID]); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), mdpEssai) {
		t.Errorf("sans élévation : %d", w.Code)
	}
	// GET: no reveal.
	if w := envoyer(h, "GET", chemin, nil, c[admin.ID]); w.Code == http.StatusOK && strings.Contains(w.Body.String(), mdpEssai) {
		t.Errorf("valeur servie en GET")
	}
	// Technician without access to the site: 404, even elevated.
	id2 := ajouter(t, d, Identifiant{Nom: "Est", Portee: PorteeSite, SiteID: 2}, complet())
	if w := reveler(h, "/sites/2/credentials/"+strconv.FormatInt(id2, 10)+"/reveal", jetons[marcNord.ID], c[marcNord.ID]); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), mdpEssai) {
		t.Errorf("sans accès : %d", w.Code)
	}
	// Credential of another site through the address of a visible site: 404.
	if w := reveler(h, "/sites/1/credentials/"+strconv.FormatInt(id2, 10)+"/reveal", jetons[marcNord.ID], c[marcNord.ID]); w.Code != http.StatusNotFound {
		t.Errorf("identifiant d'un autre site : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_revealed'`); n != avant {
		t.Errorf("refus journalisés : %d", n-avant)
	}

	// Read-only list for the technician: names, masked values, Voir button;
	// neither creation, nor link to the sheet, nor value.
	for _, u := range []int64{marcNord.ID, 6} {
		corps := envoyer(h, "GET", "/sites/1/credentials", nil, c[u]).Body.String()
		for _, m := range []string{"Switchs Nord", `data-reveler="` + chemin + `"`, `data-valeur="mdp">●●●●</span>`, `data-valeur="cle_ssh">●●●●</span>`, ">Voir</button>", `src="/static/js/reveler.js"`} {
			if !strings.Contains(corps, m) {
				t.Errorf("liste du technicien %d sans %q", u, m)
			}
		}
		for _, m := range []string{"/credentials/new", `href="` + fiche + `"`, mdpEssai, enableEssai, "communaute-nord", "PRIVATE KEY"} {
			if strings.Contains(corps, m) {
				t.Errorf("liste du technicien %d avec %q", u, m)
			}
		}
	}
	// The admin's sheet: "Voir" sets the values in the fields, still without
	// a value in the served page.
	corps := envoyer(h, "GET", fiche, nil, c[admin.ID]).Body.String()
	if !strings.Contains(corps, `data-voir-champs="`+chemin+`"`) || !strings.Contains(corps, `src="/static/js/reveler-champs.js"`) || strings.Contains(corps, mdpEssai) || strings.Contains(corps, "PRIVATE KEY") {
		t.Errorf("fiche :\n%s", corps)
	}
	// Creation, modification, removal: always admin.
	if w := envoyer(h, "GET", fiche, nil, c[marcNord.ID]); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Errorf("fiche pour le technicien : %d", w.Code)
	}
}

// TestRevelerConfirmationCoupee: identity confirmation switched off in the
// hub's settings, a visible credential is revealed without a token, logged
// the same way; the rights do not change.
func TestRevelerConfirmationCoupee(t *testing.T) {
	auth.FixerDureeElevation(0)
	t.Cleanup(func() { auth.FixerDureeElevation(auth.DureeElevationDefaut) })
	d, h, c := hub(t)
	id := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	chemin := "/sites/1/credentials/" + strconv.FormatInt(id, 10) + "/reveal"
	w := reveler(h, chemin, "", c[marcNord.ID])
	var rep struct{ Valeurs map[string]string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rep) != nil || rep.Valeurs["mdp"] != mdpEssai {
		t.Fatalf("sans jeton : %d %s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_revealed' AND detail = 'Switchs Nord · Clinique Nord'`); n != 1 {
		t.Errorf("journal : %d révélation(s)", n)
	}
	id2 := ajouter(t, d, Identifiant{Nom: "Est", Portee: PorteeSite, SiteID: 2}, complet())
	if w := reveler(h, "/sites/2/credentials/"+strconv.FormatInt(id2, 10)+"/reveal", "", c[marcNord.ID]); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), mdpEssai) {
		t.Errorf("sans accès au site : %d", w.Code)
	}
}
