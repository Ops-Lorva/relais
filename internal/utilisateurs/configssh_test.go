package utilisateurs

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

var jetonAffiche = regexp.MustCompile(`data-jeton style="overflow-wrap:anywhere">([A-Za-z0-9_-]+)</code>`)

// parcConfig prepares the jump, two sites and three boxes; Léa
// (technician) only sees site 1.
func parcConfig(t *testing.T, d *app.Deps, leaID int64) {
	t.Helper()
	d.Cfg.SSHListen, d.Cfg.URLPublique = ":2222", "https://relais.example.com"
	sites(t, d)
	for _, q := range []string{
		`INSERT INTO boitiers (id, nom, site_id, ip_tunnel) VALUES (1, 'Relais-01', 1, '10.77.0.2'), (2, 'Relais-02', 2, '10.77.0.3'), (3, 'Atelier', NULL, NULL)`,
		`UPDATE utilisateurs SET tous_sites = 0 WHERE id = ` + itoa(leaID),
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (` + itoa(leaID) + `, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// parJeton reads /ssh-config with the token in a Bearer header, from adresse.
func parJeton(h http.Handler, jeton, adresse string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/ssh-config", nil)
	r.RemoteAddr = adresse + ":40000"
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestConfigSSHProfil: the profile's link downloads the file of the boxes
// the user sees; the help lines are under the link.
func TestConfigSSHProfil(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Lea", "technicien")
	parcConfig(t, d, id)

	corps := requete(h, "GET", "/account/field", nil, c).Body.String()
	for _, m := range []string{`href="/profile/ssh-config"`, "Include ~/.ssh/relais.conf", `curl -fsH "Authorization: Bearer `, `https://relais.example.com/ssh-config -o ~/.ssh/relais.conf`} {
		if !strings.Contains(corps, m) {
			t.Errorf("profil sans %q", m)
		}
	}

	w := requete(h, "GET", "/profile/ssh-config", nil, c)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") ||
		!strings.Contains(w.Header().Get("Content-Disposition"), `filename="relais.conf"`) {
		t.Fatalf("statut %d, en-têtes %v", w.Code, w.Header())
	}
	f := w.Body.String()
	if !strings.Contains(f, "Host Relais-01\n") || !strings.Contains(f, "Host Atelier\n") || strings.Contains(f, "Relais-02") || !strings.Contains(f, "    User lea\n") {
		t.Fatalf("fichier :\n%s", f)
	}

	// Jump off: neither link nor file.
	d.Cfg.SSHListen = ""
	if corps := requete(h, "GET", "/account/field", nil, c).Body.String(); strings.Contains(corps, "/profile/ssh-config") {
		t.Error("lien affiché, rebond coupé")
	}
	if w := requete(h, "GET", "/profile/ssh-config", nil, c); w.Code != http.StatusConflict {
		t.Errorf("rebond coupé : statut %d", w.Code)
	}
}

// TestConfigSSHJeton: the token is shown once, stored hashed, serves only
// for the file; it follows the account, its rights and its revocation.
func TestConfigSSHJeton(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Lea", "technicien")
	jt := eleve(t, d, c)
	parcConfig(t, d, id)

	if w := parJeton(h, "", "192.0.2.1"); w.Code != http.StatusUnauthorized {
		t.Fatalf("sans jeton : statut %d", w.Code)
	}

	w := requete(h, "POST", "/profile/ssh-config/token", url.Values{"elevation": {jt}}, c)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("statut %d, Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
	}
	m := jetonAffiche.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatal("jeton non affiché")
	}
	jeton := m[1]
	if !strings.Contains(w.Body.String(), "Authorization: Bearer "+jeton) {
		t.Error("commande curl sans le jeton")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM jetons_config_ssh WHERE utilisateur_id = ? AND hash = ? AND revoque_le IS NULL`, id, store.HashJeton(jeton)); n != 1 {
		t.Fatal("jeton non stocké haché")
	}
	if corps := requete(h, "GET", "/account/field", nil, c).Body.String(); strings.Contains(corps, jeton) || strings.Contains(corps, "data-jeton") {
		t.Fatal("jeton réaffiché")
	}

	// The token is not worth a session.
	r := httptest.NewRequest("GET", "/account/field", nil)
	r.Header.Set("Authorization", "Bearer "+jeton)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("/profile par jeton : statut %d", rec.Code)
	}

	w = parJeton(h, jeton, "192.0.2.1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Host Relais-01\n") || strings.Contains(w.Body.String(), "Relais-02") {
		t.Fatalf("statut %d :\n%s", w.Code, w.Body.String())
	}
	jetonID := entier(t, d, `SELECT id FROM jetons_config_ssh WHERE hash = ?`, store.HashJeton(jeton))
	var detail string
	if err := d.DB.QueryRow(`SELECT detail FROM journal WHERE action = 'journal.ssh_config_downloaded' AND acteur_id = ?`, id).Scan(&detail); err != nil {
		t.Fatalf("journal : %v", err)
	}
	if !strings.Contains(detail, "#"+itoa(jetonID)) || strings.Contains(detail, jeton) {
		t.Fatalf("journal %q", detail)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0 OR instr(action, ?) > 0`, jeton, jeton); n != 0 {
		t.Fatal("secret du jeton au journal")
	}

	// Widened rights: the file follows.
	if _, err := d.DB.Exec(`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (?, 2)`, id); err != nil {
		t.Fatal(err)
	}
	if w = parJeton(h, jeton, "192.0.2.1"); !strings.Contains(w.Body.String(), "Host Relais-02\n") {
		t.Fatal("droits élargis : Relais-02 absent")
	}
	// Box added: present at the next download.
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id) VALUES (4, 'Relais-04', 1)`); err != nil {
		t.Fatal(err)
	}
	if w = parJeton(h, jeton, "192.0.2.1"); !strings.Contains(w.Body.String(), "Host Relais-04\n") {
		t.Fatal("boîtier ajouté absent")
	}

	// Account disabled: nothing any more.
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if w = parJeton(h, jeton, "192.0.2.1"); w.Code != http.StatusUnauthorized {
		t.Fatalf("compte désactivé : statut %d", w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 1 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}

	// A new token revokes the old one; the revocation cuts the new one.
	m = jetonAffiche.FindStringSubmatch(requete(h, "POST", "/profile/ssh-config/token", url.Values{"elevation": {jt}}, c).Body.String())
	if m == nil || m[1] == jeton {
		t.Fatal("nouveau jeton non tiré")
	}
	if w = parJeton(h, jeton, "192.0.2.2"); w.Code != http.StatusUnauthorized {
		t.Fatalf("ancien jeton : statut %d", w.Code)
	}
	if w = parJeton(h, m[1], "192.0.2.2"); w.Code != http.StatusOK {
		t.Fatalf("nouveau jeton : statut %d", w.Code)
	}
	if w := requete(h, "POST", "/profile/ssh-config/token/revoke", url.Values{}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("révocation : statut %d", w.Code)
	}
	if w = parJeton(h, m[1], "192.0.2.2"); w.Code != http.StatusUnauthorized {
		t.Fatalf("jeton révoqué : statut %d", w.Code)
	}
	for _, action := range []string{"journal.ssh_config_token_created", "journal.ssh_config_token_revoked"} {
		if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = ? AND acteur_id = ?`, action, id); n == 0 {
			t.Errorf("journal sans %s", action)
		}
	}
}

// TestDesactiverRevoqueJetonConfig: a disabled account loses its token,
// which does not come back on reactivation.
func TestDesactiverRevoqueJetonConfig(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	id, c := compte(t, d, "Lea", "technicien")
	jt := eleve(t, d, c)
	parcConfig(t, d, id)
	m := jetonAffiche.FindStringSubmatch(requete(h, "POST", "/profile/ssh-config/token", url.Values{"elevation": {jt}}, c).Body.String())
	if m == nil {
		t.Fatal("jeton non affiché")
	}
	for _, action := range []string{"disable", "enable"} {
		if w := requete(h, "POST", "/users/"+itoa(id)+"/"+action, url.Values{}, admin); w.Code != http.StatusOK {
			t.Fatalf("%s : %d", action, w.Code)
		}
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM jetons_config_ssh WHERE utilisateur_id = ? AND revoque_le IS NULL`, id); n != 0 {
		t.Fatal("jeton non révoqué à la désactivation")
	}
	if w := parJeton(h, m[1], "192.0.2.9"); w.Code != http.StatusUnauthorized {
		t.Fatalf("après réactivation : statut %d", w.Code)
	}
}

// TestConfigSSHDebit: the token reads are limited per address, good or
// bad.
func TestConfigSSHDebit(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Lea", "technicien")
	jt := eleve(t, d, c)
	parcConfig(t, d, id)
	m := jetonAffiche.FindStringSubmatch(requete(h, "POST", "/profile/ssh-config/token", url.Values{"elevation": {jt}}, c).Body.String())
	if m == nil {
		t.Fatal("jeton non affiché")
	}
	bloque := false
	for i := 0; i < 30 && !bloque; i++ {
		bloque = parJeton(h, "faux", "198.51.100.7").Code == http.StatusTooManyRequests
	}
	if !bloque {
		t.Fatal("aucune limite de débit")
	}
	if w := parJeton(h, m[1], "198.51.100.7"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("adresse bloquée : statut %d", w.Code)
	}
	if w := parJeton(h, m[1], "198.51.100.8"); w.Code != http.StatusOK {
		t.Fatalf("autre adresse : statut %d", w.Code)
	}
}
