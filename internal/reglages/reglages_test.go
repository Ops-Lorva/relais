package reglages

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

var (
	admin = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	tech  = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
)

// hub rend des dépendances de test, avec les deux utilisateurs en base et
// les routes montées.
func hub(t *testing.T) (*app.Deps, *http.ServeMux) {
	t.Helper()
	d := apptest.Deps(t)
	for _, u := range []*app.Utilisateur{admin, tech} {
		if _, err := d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (?, ?, ?, ?, 'x', 0)`,
			u.ID, strings.ToLower(u.Role)+"@exemple.test", u.Nom, u.Role); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	Register(mux, d)
	return d, mux
}

func formulaire() url.Values {
	return url.Values{
		"wifi_nom":          {"Relais"},
		"wifi_mdp":          {""},
		"web_reseau_client": {"technicien"},
		"maj_agent":         {"auto"},
		"fuseau":            {"Europe/Paris"},
		"ntp":               {"pool.ntp.org"},
		"dns_secours":       {"1.1.1.1,9.9.9.9"},
	}
}

func poster(mux *http.ServeMux, chemin string, f url.Values, u *app.Utilisateur) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", chemin, strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
	return w
}

func lirePage(mux *http.ServeMux, u *app.Utilisateur) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/settings/devices", nil), u), "fr"))
	return w
}

func courants(t *testing.T, d *app.Deps) agentproto.Reglages {
	t.Helper()
	r, err := Courants(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func ajouterBoitier(t *testing.T, d *app.Deps, nom string, ipTunnel any, version int64) {
	t.Helper()
	if _, err := d.DB.Exec(`INSERT INTO boitiers (nom, ip_tunnel, reglages_version) VALUES (?, ?, ?)`, nom, ipTunnel, version); err != nil {
		t.Fatal(err)
	}
}

// connecterBoitier inscrit le boîtier id et le connecte : les réglages ne
// partent qu'aux boîtiers connus et non révoqués.
func connecterBoitier(t *testing.T, d *app.Deps, id int64) {
	t.Helper()
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom) VALUES (?, ?)`, id, fmt.Sprintf("Relais-%02d", id)); err != nil {
		t.Fatal(err)
	}
	d.Agents.(*apptest.FauxAgents).Connectes[id] = true
}

func TestDefauts(t *testing.T) {
	d, _ := hub(t)
	r := courants(t, d)
	if r.Version != 1 || r.WifiNom != "Relais" || r.WifiMotDePasse != "" || r.SSHMotDePasse ||
		r.WebReseauClient != "technicien" || r.MajAgent != "auto" || r.Fuseau != "Europe/Paris" || r.NTP != "pool.ntp.org" ||
		strings.Join(r.DNSSecours, ",") != "1.1.1.1,9.9.9.9" {
		t.Errorf("défauts : %+v", r)
	}
}

func TestEnregistrer(t *testing.T) {
	d, mux := hub(t)
	f := formulaire()
	f.Set("wifi_nom", "Relais-Gestion")
	f.Set("ssh_mdp", "1")
	f.Set("web_reseau_client", "tous")
	f.Set("maj_agent", "manuel")
	f.Set("fuseau", "America/Chicago")
	f.Set("ntp", "10.0.0.1")
	f.Set("dns_secours", "9.9.9.9, 2620:fe::fe")
	w := poster(mux, "/settings", f, admin)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("code %d\n%s", w.Code, w.Body)
	}
	r := courants(t, d)
	if r.Version != 2 || r.WifiNom != "Relais-Gestion" || !r.SSHMotDePasse || r.WebReseauClient != "tous" || r.MajAgent != "manuel" ||
		r.Fuseau != "America/Chicago" || r.NTP != "10.0.0.1" || strings.Join(r.DNSSecours, ",") != "9.9.9.9,2620:fe::fe" {
		t.Errorf("réglages : %+v", r)
	}
	var action string
	var detail string
	d.DB.QueryRow(`SELECT action, detail FROM journal WHERE acteur_id = ?`, admin.ID).Scan(&action, &detail)
	if action != "settings.audit.updated" || detail != "v2" {
		t.Errorf("journal : %q", action)
	}
}

func TestSecretsChiffres(t *testing.T) {
	d, mux := hub(t)
	f := formulaire()
	f.Set("wifi_mdp", "motdepasse-wifi-1")
	if w := poster(mux, "/settings", f, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("code %d\n%s", w.Code, w.Body)
	}
	for cle, clair := range map[string]string{"wifi_mdp": "motdepasse-wifi-1"} {
		var valeur []byte
		var chiffre int
		if err := d.DB.QueryRow(`SELECT valeur, chiffre FROM reglages WHERE cle = ?`, cle).Scan(&valeur, &chiffre); err != nil {
			t.Fatal(err)
		}
		if chiffre != 1 || strings.Contains(string(valeur), clair) {
			t.Errorf("%s stocké en clair (chiffre=%d)", cle, chiffre)
		}
	}
	r := courants(t, d)
	if r.WifiMotDePasse != "motdepasse-wifi-1" {
		t.Errorf("Courants : %q", r.WifiMotDePasse)
	}
}

func TestSecretJamaisDansHTML(t *testing.T) {
	_, mux := hub(t)
	f := formulaire()
	f.Set("wifi_mdp", "motdepasse-wifi-1")
	poster(mux, "/settings", f, admin)
	corps := lirePage(mux, admin).Body.String()
	if strings.Contains(corps, "motdepasse-wifi-1") {
		t.Error("secret dans la page")
	}
	// Formulaire refusé : les secrets saisis ne reviennent pas non plus.
	f.Set("wifi_mdp", "autre-motdepasse-2")
	f.Set("ntp", "pas un hôte!")
	w := poster(mux, "/settings", f, admin)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("code %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "autre-motdepasse-2") {
		t.Error("secret saisi renvoyé dans la page")
	}
}

func TestChampVideInchange(t *testing.T) {
	d, mux := hub(t)
	f := formulaire()
	f.Set("wifi_mdp", "motdepasse-wifi-1")
	poster(mux, "/settings", f, admin)
	f.Set("wifi_mdp", "")
	f.Set("wifi_nom", "Autre")
	if w := poster(mux, "/settings", f, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("code %d", w.Code)
	}
	r := courants(t, d)
	if r.WifiMotDePasse != "motdepasse-wifi-1" || r.WifiNom != "Autre" || r.Version != 3 {
		t.Errorf("réglages : %+v", r)
	}
}

func TestValidation(t *testing.T) {
	cas := []struct {
		nom, cle, valeur, message string
	}{
		{"wifi court", "wifi_mdp", "7caract", "mot de passe Wi‑Fi"},
		{"wifi non ascii", "wifi_mdp", "motdepasséé", "mot de passe Wi‑Fi"},
		{"nom wifi vide", "wifi_nom", "", "nom du Wi‑Fi"},
		{"nom wifi long", "wifi_nom", strings.Repeat("é", 17), "nom du Wi‑Fi"},
		{"fuseau", "fuseau", "Asia/Tokyo", "fuseau"},
		{"web", "web_reseau_client", "parfois", "Accès à la page web"},
		{"maj", "maj_agent", "jamais", "Mises à jour"},
		{"ntp", "ntp", "pas un hôte!", "NTP"},
		{"dns", "dns_secours", "1.1.1.1, x", "DNS"},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			d, mux := hub(t)
			f := formulaire()
			f.Set(c.cle, c.valeur)
			f.Set("wifi_nom", map[bool]string{true: c.valeur, false: "Changé"}[c.cle == "wifi_nom"])
			w := poster(mux, "/settings", f, admin)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.message) {
				t.Fatalf("code %d, %q attendu\n%s", w.Code, c.message, w.Body)
			}
			var n int
			d.DB.QueryRow(`SELECT COUNT(*) FROM reglages`).Scan(&n)
			if r := courants(t, d); n != 0 || r.Version != 1 {
				t.Errorf("enregistré malgré l'erreur : %d lignes, %+v", n, r)
			}
			if len(d.Agents.(*apptest.FauxAgents).Envois()) != 0 {
				t.Error("diffusé malgré l'erreur")
			}
		})
	}
}

func reglagesEnvoyes(t *testing.T, d *app.Deps, boitierID int64) []agentproto.Reglages {
	t.Helper()
	var l []agentproto.Reglages
	for _, e := range d.Agents.(*apptest.FauxAgents).Envois() {
		if e.BoitierID != boitierID || e.Message.Type != agentproto.TReglages {
			continue
		}
		var r agentproto.Reglages
		if err := e.Message.Lire(&r); err != nil {
			t.Fatal(err)
		}
		l = append(l, r)
	}
	return l
}

func TestDiffusion(t *testing.T) {
	d, mux := hub(t)
	connecterBoitier(t, d, 3)
	ancienne := courants(t, d).Version
	f := formulaire()
	f.Set("wifi_mdp", "motdepasse-wifi-1")
	poster(mux, "/settings", f, admin)
	l := reglagesEnvoyes(t, d, 3)
	if len(l) != 1 || l[0].Version != ancienne+1 || l[0].WifiMotDePasse != "motdepasse-wifi-1" {
		t.Fatalf("envoyés : %+v", l)
	}
}

func TestEnvoiALaConnexion(t *testing.T) {
	d, mux := hub(t)
	poster(mux, "/settings", formulaire(), admin)
	d.Agents.(*apptest.FauxAgents).Connecter(7)
	l := reglagesEnvoyes(t, d, 7)
	if len(l) != 1 || l[0].Version != courants(t, d).Version || l[0].Version != 2 {
		t.Fatalf("envoyés à la connexion : %+v", l)
	}
}

// TestReglagesSansCarteTunnel : le réseau du tunnel se règle dans
// /settings/network ; /settings n'en a plus la carte et ignore les champs.
func TestReglagesSansCarteTunnel(t *testing.T) {
	d, mux := hub(t)
	corps := lirePage(mux, admin).Body.String()
	if strings.Contains(corps, `name="tunnel_reseau"`) || strings.Contains(corps, `name="tunnel_port"`) || strings.Contains(corps, "Réseau du tunnel") {
		t.Error("carte du tunnel encore dans /settings")
	}
	if !strings.Contains(corps, `class="on" href="/settings/devices"`) || !strings.Contains(corps, `href="/settings/network"`) {
		t.Error("sous-navigation des réglages absente")
	}
	f := formulaire()
	f.Set("tunnel_reseau", "10.88.0.0/24")
	f.Set("tunnel_port", "51900")
	if w := poster(mux, "/settings", f, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("code %d\n%s", w.Code, w.Body)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM reglages WHERE cle IN ('tunnel_reseau', 'tunnel_port')`).Scan(&n)
	if n != 0 {
		t.Errorf("%d réglage(s) du tunnel écrit(s) par /settings", n)
	}
}

// TestReglagesModifiesPublie : chaque enregistrement publie reglages.modifies.
func TestReglagesModifiesPublie(t *testing.T) {
	d, mux := hub(t)
	recus := make(chan evenements.Evenement, 4)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	if w := poster(mux, "/settings", formulaire(), admin); w.Code != http.StatusSeeOther {
		t.Fatalf("code %d", w.Code)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.ReglagesModifies || e.ActeurID == nil || *e.ActeurID != admin.ID || e.Detail["version"] != "2" {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reglages.modifies non publié")
	}
}

func TestAppliqueSur(t *testing.T) {
	d, mux := hub(t)
	ajouterBoitier(t, d, "Relais-01", nil, 1)
	ajouterBoitier(t, d, "Relais-02", nil, 0)
	ajouterBoitier(t, d, "Relais-03", nil, 0)
	d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE nom = 'Relais-03'`)
	corps := lirePage(mux, admin).Body.String()
	if !strings.Contains(corps, "1 sur 2 boîtiers<") || !strings.Contains(corps, "Relais-02") || strings.Contains(corps, "Relais-03") {
		t.Errorf("page :\n%s", corps)
	}
}

// TestChiffrementDansDonnees : la carte Chiffrement est dans Réglages ›
// Données (paquet sauvegardes), plus dans Boîtiers.
func TestChiffrementDansDonnees(t *testing.T) {
	_, mux := hub(t)
	if strings.Contains(lirePage(mux, admin).Body.String(), "<h2>Chiffrement") {
		t.Error("carte Chiffrement encore dans Boîtiers")
	}
}

func TestTechnicienRefuse(t *testing.T) {
	d, mux := hub(t)
	if w := lirePage(mux, tech); w.Code != http.StatusForbidden {
		t.Errorf("GET : %d", w.Code)
	}
	if w := poster(mux, "/settings", formulaire(), tech); w.Code != http.StatusForbidden {
		t.Errorf("POST : %d", w.Code)
	}
	if w := poster(mux, "/settings/wifi/rotate", url.Values{"confirm": {"1"}}, tech); w.Code != http.StatusForbidden {
		t.Errorf("POST mdp : %d", w.Code)
	}
	if courants(t, d).Version != 1 {
		t.Error("réglages modifiés")
	}
}

func TestAfficherMotDePasseWifi(t *testing.T) {
	_, mux := hub(t)
	f := formulaire()
	f.Set("wifi_mdp", "motdepasse-wifi-1")
	poster(mux, "/settings", f, admin)
	corps := lirePage(mux, admin).Body.String()
	champ := regexp.MustCompile(`<input [^>]*name="wifi_mdp"[^>]*>`).FindString(corps)
	if champ == "" {
		t.Fatalf("champ wifi_mdp absent\n%s", corps)
	}
	if !strings.Contains(champ, `type="password"`) || !strings.Contains(champ, `id="wifi_mdp"`) {
		t.Errorf("champ : %s", champ)
	}
	// Champ vide : seul ce qui est tapé peut être affiché.
	if strings.Contains(champ, "value=") || strings.Contains(corps, "motdepasse-wifi-1") {
		t.Errorf("mot de passe stocké renvoyé : %s", champ)
	}
	bouton := regexp.MustCompile(`<button [^>]*data-afficher="wifi_mdp"[^>]*>([^<]*)</button>`).FindStringSubmatch(corps)
	if bouton == nil {
		t.Fatalf("bouton afficher absent\n%s", corps)
	}
	for _, m := range []string{`type="button"`, `aria-controls="wifi_mdp"`, `aria-pressed="false"`} {
		if !strings.Contains(bouton[0], m) {
			t.Errorf("bouton sans %s : %s", m, bouton[0])
		}
	}
	if bouton[1] != "Afficher" {
		t.Errorf("libellé %q", bouton[1])
	}
	if !strings.Contains(corps, `<script src="/static/js/afficher.js"></script>`) {
		t.Error("script afficher.js non chargé")
	}
}

func TestReglagesSansPIN(t *testing.T) {
	d, mux := hub(t)
	// Un PIN global laissé par une version précédente reste en base, ignoré.
	ancien, err := d.Cles.Sceller([]byte("4829"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('pin_technicien', ?, 1)`, ancien); err != nil {
		t.Fatal(err)
	}
	f := formulaire()
	f.Set("pin_technicien", "482913")
	if w := poster(mux, "/settings", f, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("code %d\n%s", w.Code, w.Body)
	}
	var valeur []byte
	if err := d.DB.QueryRow(`SELECT valeur FROM reglages WHERE cle = 'pin_technicien'`).Scan(&valeur); err != nil {
		t.Fatalf("ligne pin_technicien perdue : %v", err)
	}
	if clair, err := d.Cles.Ouvrir(valeur); err != nil || string(clair) != "4829" {
		t.Errorf("pin_technicien réécrit : %q %v", clair, err)
	}
	if corps := lirePage(mux, admin).Body.String(); strings.Contains(corps, "pin_technicien") || strings.Contains(corps, "PIN") {
		t.Error("champ PIN encore dans la page")
	}
	m, err := agentproto.Nouveau(agentproto.TReglages, courants(t, d))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(m.Data); strings.Contains(s, "pin") || strings.Contains(s, "4829") || strings.Contains(s, "482913") {
		t.Errorf("PIN dans les réglages poussés : %s", s)
	}
}

func TestEnregistrerWifi(t *testing.T) {
	d, _ := hub(t)
	connecterBoitier(t, d, 3)
	ctx := context.Background()
	for _, c := range []struct{ nom, mdp string }{{"", "motdepasse-wifi-1"}, {strings.Repeat("x", 33), ""}, {"Relais", "court"}, {"Relais", "motdepasséé"}} {
		if err := EnregistrerWifi(ctx, d, admin, c.nom, c.mdp); !errors.Is(err, ErrWifiInvalide) {
			t.Errorf("%q / %q : %v", c.nom, c.mdp, err)
		}
	}
	if r := courants(t, d); r.Version != 1 || len(reglagesEnvoyes(t, d, 3)) != 0 {
		t.Fatalf("enregistré malgré l'erreur : %+v", r)
	}
	if err := EnregistrerWifi(ctx, d, admin, "Relais-Gestion", "motdepasse-wifi-1"); err != nil {
		t.Fatal(err)
	}
	r := courants(t, d)
	if r.Version != 2 || r.WifiNom != "Relais-Gestion" || r.WifiMotDePasse != "motdepasse-wifi-1" {
		t.Fatalf("réglages : %+v", r)
	}
	if l := reglagesEnvoyes(t, d, 3); len(l) != 1 || l[0].WifiNom != "Relais-Gestion" {
		t.Errorf("envoyés : %+v", l)
	}
	// Mot de passe vide : inchangé.
	if err := EnregistrerWifi(ctx, d, nil, "Autre", ""); err != nil {
		t.Fatal(err)
	}
	if r := courants(t, d); r.WifiNom != "Autre" || r.WifiMotDePasse != "motdepasse-wifi-1" || r.Version != 3 {
		t.Errorf("réglages : %+v", r)
	}
}

// TestValidationTraduite : les erreurs de saisie suivent la langue de la
// requête.
func TestValidationTraduite(t *testing.T) {
	_, mux := hub(t)
	f := formulaire()
	f.Set("ntp", "pas un hôte!")
	r := httptest.NewRequest("POST", "/settings", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, admin), "es"))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Servidor NTP: se espera un nombre de host o una dirección IP") {
		t.Fatalf("code %d\n%s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "<h1>Ajustes</h1>") {
		t.Error("page hors de l'espagnol")
	}
}

// TestFuseauEffectif : une seule source pour le fuseau du hub ; sans
// réglage, le défaut montré par /settings et poussé aux boîtiers ; un
// réglage illisible retombe sur ce même défaut.
func TestFuseauEffectif(t *testing.T) {
	d, _ := hub(t)
	ctx := context.Background()
	if loc := Fuseau(ctx, d); loc.String() != courants(t, d).Fuseau || loc.String() != "Europe/Paris" {
		t.Errorf("sans réglage : %s (boîtiers : %s)", loc, courants(t, d).Fuseau)
	}
	if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('fuseau', 'America/Chicago', 0)`); err != nil {
		t.Fatal(err)
	}
	if loc := Fuseau(ctx, d); loc.String() != "America/Chicago" {
		t.Errorf("réglé : %s", loc)
	}
	if _, err := d.DB.Exec(`UPDATE reglages SET valeur = 'Mars/Olympus' WHERE cle = 'fuseau'`); err != nil {
		t.Fatal(err)
	}
	if loc := Fuseau(ctx, d); loc.String() != "Europe/Paris" {
		t.Errorf("illisible : %s", loc)
	}
}
