package configs

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

const (
	lea   = 1 // technicienne du site 1
	marc  = 2 // technicien du site 2
	bruno = 3 // admin
)

// hub monte les pages derrière l'authentification et ouvre une session
// TOTP (sans passkey : l'élévation exige un jeton) par utilisateur.
func hub(t *testing.T, d *app.Deps) (http.Handler, map[int64]*http.Cookie) {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, d)
	cookies := map[int64]*http.Cookie{}
	for _, id := range []int64{lea, marc, bruno} {
		jeton := "session-" + strconv.FormatInt(id, 10)
		if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
			store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		cookies[id] = &http.Cookie{Name: "relais_session", Value: jeton}
	}
	return auth.Middleware(d, mux), cookies
}

// eleve rend un jeton d'élévation valide pour la session du cookie.
func eleve(t *testing.T, d *app.Deps, c *http.Cookie) string {
	t.Helper()
	jeton := "elevation-" + c.Value
	if _, err := d.DB.Exec(`INSERT OR IGNORE INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	return jeton
}

func envoyer(h http.Handler, methode, chemin string, f url.Values, c *http.Cookie) *httptest.ResponseRecorder {
	var r *http.Request
	if f != nil {
		r = httptest.NewRequest(methode, chemin, strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(methode, chemin, nil)
	}
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// deposerEssai garde la configuration d'essai de sw-etage2 et rend l'id
// de sa version.
func deposerEssai(t *testing.T, d *app.Deps, contenu []byte) int64 {
	t.Helper()
	if err := Deposer(context.Background(), d, 1, "h-0000000000000001", "running.txt", agentproto.TypeDepotRunning, bytes.NewReader(contenu)); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := d.DB.QueryRow(`SELECT MAX(id) FROM configs`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// sansSecret échoue si le corps porte un secret de la configuration
// d'essai.
func sansSecret(t *testing.T, quoi, corps string) {
	t.Helper()
	for _, s := range secretsEssai {
		if strings.Contains(corps, s) {
			t.Errorf("%s : secret %q en clair", quoi, s)
		}
	}
}

// TestAfficherSecretsElevation : la version s'affiche masquée ;
// « Afficher les secrets » et le téléchargement en clair exigent
// l'élévation, sont réservés aux admins et aux techniciens du site, et
// laissent une ligne de journal avec l'équipement et la version.
func TestAfficherSecretsElevation(t *testing.T) {
	d := preparer(t)
	h, c := hub(t, d)
	id := deposerEssai(t, d, configEssai(t))
	version := "/configs/" + strconv.FormatInt(id, 10)

	w := envoyer(h, "GET", version, nil, c[lea])
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "hostname sw-etage2") || !strings.Contains(w.Body.String(), Masque) {
		t.Fatalf("version masquée : %d", w.Code)
	}
	sansSecret(t, "version", w.Body.String())

	journal := func() int {
		return compter(t, d, `SELECT COUNT(*) FROM journal WHERE action LIKE 'configs.audit.secrets%'`)
	}
	for _, chemin := range []string{version + "/secrets", version + "/download/clear"} {
		// Sans élévation : refusé, rien en clair, rien au journal.
		w = envoyer(h, "GET", chemin, nil, c[lea])
		if w.Code != http.StatusForbidden {
			t.Errorf("%s sans élévation : %d", chemin, w.Code)
		}
		sansSecret(t, chemin+" sans élévation", w.Body.String())
		// Technicien d'un autre site, même élevé : introuvable.
		w = envoyer(h, "GET", chemin+"?elevation="+eleve(t, d, c[marc]), nil, c[marc])
		if w.Code != http.StatusNotFound {
			t.Errorf("%s par Marc : %d", chemin, w.Code)
		}
		sansSecret(t, chemin+" par Marc", w.Body.String())
	}
	if n := journal(); n != 0 {
		t.Fatalf("%d ligne(s) de journal sans affichage", n)
	}

	for _, u := range []int64{lea, bruno} {
		j := eleve(t, d, c[u])
		w = envoyer(h, "GET", version+"/secrets?elevation="+j, nil, c[u])
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Bgp-Clair") {
			t.Fatalf("secrets affichés à %d : %d", u, w.Code)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("secrets en cache : %q", cc)
		}
		w = envoyer(h, "GET", version+"/download/clear?elevation="+j, nil, c[u])
		if w.Code != http.StatusOK || w.Body.String() != string(configEssai(t)) {
			t.Fatalf("téléchargement en clair par %d : %d", u, w.Code)
		}
	}
	var acteur int64
	var detail string
	if err := d.DB.QueryRow(`SELECT acteur_id, detail FROM journal WHERE action = 'configs.audit.secrets_shown' ORDER BY id LIMIT 1`).Scan(&acteur, &detail); err != nil {
		t.Fatal(err)
	}
	if acteur != lea || !strings.Contains(detail, "sw-etage2") || !strings.Contains(detail, "FOC1") || !strings.Contains(detail, fmt.Sprint(id)) {
		t.Fatalf("journal : %d %q", acteur, detail)
	}
	if n := journal(); n != 4 {
		t.Fatalf("%d ligne(s) de journal, 4 attendues", n)
	}
	sansSecret(t, "journal", journalComplet(t, d))

	// Boîtier sans site : admin seulement.
	d.DB.Exec(`UPDATE configs SET site_id = NULL`)
	if w := envoyer(h, "GET", version+"/secrets?elevation="+eleve(t, d, c[lea]), nil, c[lea]); w.Code == http.StatusOK {
		t.Error("secrets d'une version sans site affichés à un technicien")
	}
	if w := envoyer(h, "GET", version+"/secrets?elevation="+eleve(t, d, c[bruno]), nil, c[bruno]); w.Code != http.StatusOK {
		t.Errorf("secrets d'une version sans site refusés à l'admin : %d", w.Code)
	}
}

func journalComplet(t *testing.T, d *app.Deps) string {
	t.Helper()
	rows, err := d.DB.Query(`SELECT action || ' ' || IFNULL(detail, '') FROM journal`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var l string
		rows.Scan(&l)
		b.WriteString(l + "\n")
	}
	return b.String()
}

// TestTelechargementMasque : le téléchargement par défaut est masqué,
// sans élévation.
func TestTelechargementMasque(t *testing.T) {
	d := preparer(t)
	h, c := hub(t, d)
	id := deposerEssai(t, d, configEssai(t))
	w := envoyer(h, "GET", fmt.Sprintf("/configs/%d/download", id), nil, c[lea])
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("téléchargement : %d %q", w.Code, w.Header().Get("Content-Disposition"))
	}
	if w.Body.String() != Masquer(string(configEssai(t))) {
		t.Fatal("téléchargement différent de la version masquée")
	}
	sansSecret(t, "téléchargement", w.Body.String())
}

// TestComparaisonMasquee : le masquage précède la comparaison ; un secret
// changé n'apparaît ni avant ni après, une ligne changée apparaît.
func TestComparaisonMasquee(t *testing.T) {
	d := preparer(t)
	h, c := hub(t, d)
	avant := configEssai(t)
	a := deposerEssai(t, d, avant)
	apres := strings.Replace(string(avant), "snmp-server community Pr1v-RW RW", "snmp-server community Nouveau-RW RW", 1)
	apres = strings.Replace(apres, " description Uplink vers 192.0.2.1", " description Uplink vers 192.0.2.254", 1)
	b := deposerEssai(t, d, []byte(apres))
	w := envoyer(h, "GET", fmt.Sprintf("/configs/compare?a=%d&b=%d", a, b), nil, c[lea])
	if w.Code != http.StatusOK {
		t.Fatalf("comparaison : %d", w.Code)
	}
	corps := w.Body.String()
	sansSecret(t, "comparaison", corps)
	if strings.Contains(corps, "Nouveau-RW") {
		t.Error("nouveau secret en clair dans la comparaison")
	}
	if !strings.Contains(corps, "192.0.2.254") || !strings.Contains(corps, "Uplink vers 192.0.2.1") {
		t.Error("ligne changée absente de la comparaison")
	}
	// Masquée des deux côtés, la ligne au secret changé est égale.
	for _, o := range Comparer(decouper(Masquer(string(avant))), decouper(Masquer(apres))) {
		if o.Genre != Egal && strings.Contains(o.Texte, "community") {
			t.Errorf("ligne au secret changé montrée comme changée : %q", o.Texte)
		}
	}
	// Une version d'un autre site : introuvable.
	if w := envoyer(h, "GET", fmt.Sprintf("/configs/compare?a=%d&b=%d", a, b), nil, c[marc]); w.Code != http.StatusNotFound {
		t.Errorf("comparaison par Marc : %d", w.Code)
	}
}

// TestAutreSite : un technicien ne voit ni ne classe les configurations
// d'un autre site.
func TestAutreSite(t *testing.T) {
	d := preparer(t)
	h, c := hub(t, d)
	id := deposerEssai(t, d, configEssai(t))
	if err := Deposer(context.Background(), d, 1, "", "inconnu-confg", "", strings.NewReader("hostname inconnu\n")); err != nil {
		t.Fatal(err)
	}
	var aClasser int64
	d.DB.QueryRow(`SELECT id FROM configs WHERE a_classer = 1`).Scan(&aClasser)

	for _, chemin := range []string{
		fmt.Sprintf("/configs/%d", id), fmt.Sprintf("/configs/%d/download", id), "/configs?equipment=10",
		fmt.Sprintf("/configs/%d", aClasser),
	} {
		if w := envoyer(h, "GET", chemin, nil, c[marc]); w.Code != http.StatusNotFound {
			t.Errorf("%s par Marc : %d", chemin, w.Code)
		}
	}
	w := envoyer(h, "GET", "/configs", nil, c[marc])
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "sw-etage2") || strings.Contains(w.Body.String(), "inconnu-confg") {
		t.Fatalf("liste de Marc : %d", w.Code)
	}
	w = envoyer(h, "GET", "/configs", nil, c[lea])
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "inconnu-confg") {
		t.Fatalf("liste de Léa : %d", w.Code)
	}
	if w := envoyer(h, "GET", "/configs?equipment=10", nil, c[lea]); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "FOC1") {
		t.Fatalf("historique de sw-etage2 : %d", w.Code)
	}

	// Classer : Marc ne peut pas ; Léa pas vers un équipement d'un autre
	// site ; vers sw-accueil, oui.
	classer := fmt.Sprintf("/configs/%d/classify", aClasser)
	if w := envoyer(h, "POST", classer, url.Values{"equipement": {"12"}}, c[marc]); w.Code != http.StatusNotFound {
		t.Errorf("classement par Marc : %d", w.Code)
	}
	if w := envoyer(h, "POST", classer, url.Values{"equipement": {"11"}}, c[lea]); w.Code != http.StatusBadRequest {
		t.Errorf("classement vers un autre site : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE a_classer = 1`); n != 1 {
		t.Fatal("classée par un refus")
	}
	if w := envoyer(h, "POST", classer, url.Values{"equipement": {"12"}}, c[lea]); w.Code != http.StatusSeeOther {
		t.Fatalf("classement : %d %s", w.Code, w.Body.String())
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE id = ? AND equipement_id = 12 AND serie = 'FOC3' AND a_classer = 0`, aClasser); n != 1 {
		t.Fatal("non classée")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'configs.audit.classified' AND acteur_id = ?`, lea); n != 1 {
		t.Fatal("classement non journalisé")
	}
}

// TestClasserDroits : classer modifie configs, réservé aux admins et aux
// techniciens du site de la version ; un rôle en lecture seule ou client,
// un technicien sans droit sur le site, un équipement d'un autre site
// sont refusés ; le formulaire n'est montré qu'à qui peut classer.
func TestClasserDroits(t *testing.T) {
	d := preparer(t)
	h, c := hub(t, d)
	if err := Deposer(context.Background(), d, 1, "", "inconnu-confg", "", strings.NewReader("hostname inconnu\n")); err != nil {
		t.Fatal(err)
	}
	var id int64
	d.DB.QueryRow(`SELECT id FROM configs WHERE a_classer = 1`).Scan(&id)
	classer := fmt.Sprintf("/configs/%d/classify", id)
	encore := func() bool {
		return compter(t, d, `SELECT COUNT(*) FROM configs WHERE id = ? AND a_classer = 1`, id) == 1
	}

	// Rôles hors du schéma actuel (lecture seule, client) : refusés par le
	// gestionnaire lui-même, même avec tous les sites.
	mux := http.NewServeMux()
	Register(mux, d)
	for _, role := range []string{"lecture", "client", ""} {
		u := &app.Utilisateur{ID: 9, Nom: role, Role: role, TousSites: true}
		r := httptest.NewRequest("POST", classer, strings.NewReader(url.Values{"equipement": {"12"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, apptest.ConnecterComme(r, u))
		if w.Code != http.StatusForbidden || !encore() {
			t.Errorf("rôle %q : %d", role, w.Code)
		}
	}
	// Version sans site : visible de tous, classable par l'admin seul.
	d.DB.Exec(`UPDATE configs SET site_id = NULL WHERE id = ?`, id)
	d.DB.Exec(`UPDATE equipements SET site_id = NULL WHERE id = 12`)
	if w := envoyer(h, "GET", fmt.Sprintf("/configs/%d", id), nil, c[marc]); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "/classify") {
		t.Errorf("formulaire montré à Marc : %d", w.Code)
	}
	if w := envoyer(h, "POST", classer, url.Values{"equipement": {"12"}}, c[marc]); w.Code != http.StatusForbidden || !encore() {
		t.Errorf("version sans site classée par Marc : %d", w.Code)
	}
	d.DB.Exec(`UPDATE configs SET site_id = 1 WHERE id = ?`, id)
	d.DB.Exec(`UPDATE equipements SET site_id = 1 WHERE id = 12`)

	// Équipement branché sur le boîtier mais d'un autre site (boîtier
	// déplacé) : refusé.
	d.DB.Exec(`UPDATE equipements SET boitier_id = 1 WHERE id = 11`)
	if w := envoyer(h, "POST", classer, url.Values{"equipement": {"11"}}, c[lea]); w.Code != http.StatusBadRequest || !encore() {
		t.Errorf("équipement d'un autre site : %d", w.Code)
	}
	// Technicienne du site : formulaire montré, sans l'équipement de
	// l'autre site ; classement accepté et journalisé.
	w := envoyer(h, "GET", fmt.Sprintf("/configs/%d", id), nil, c[lea])
	if !strings.Contains(w.Body.String(), "/classify") || strings.Contains(w.Body.String(), "FOC2") {
		t.Error("formulaire de Léa absent ou avec un équipement d'un autre site")
	}
	if w := envoyer(h, "POST", classer, url.Values{"equipement": {"12"}}, c[lea]); w.Code != http.StatusSeeOther || encore() {
		t.Fatalf("classement par Léa : %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'configs.audit.classified' AND acteur_id = ? AND detail LIKE '%FOC3%'`, lea); n != 1 {
		t.Fatal("classement non journalisé")
	}
}
