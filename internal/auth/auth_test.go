package auth

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// hub mounts authentication, passkeys enabled, in front of protected
// pages: /devices, /settings, /api/test and /ws/terminal (elevation
// required).
func hub(t *testing.T) (*app.Deps, http.Handler) {
	t.Helper()
	d := apptest.Deps(t)
	d.Cfg.URLPublique = origineHub
	d.Cfg.RPID = "relais.example.com"
	mux := http.NewServeMux()
	Monter(mux, d)
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("parc de " + app.UtilisateurDe(r.Context()).Email))
	})
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("réglages")) })
	mux.HandleFunc("GET /api/test", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) })
	mux.HandleFunc("GET /ws/terminal", ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("terminal"))
	}))
	return d, Middleware(d, mux)
}

func requete(h http.Handler, methode, chemin string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var corps *strings.Reader
	if form != nil {
		corps = strings.NewReader(form.Encode())
	} else {
		corps = strings.NewReader("")
	}
	r := httptest.NewRequest(methode, chemin, corps)
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Accept-Language", "fr") // the tests read the pages in French
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func cookieSession(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == "relais_session" && c.Value != "" {
			return c
		}
	}
	t.Fatalf("pas de cookie relais_session (statut %d)", w.Code)
	return nil
}

// jetonInstallation runs PreparerInstallation and reads the token back
// from the log.
func jetonInstallation(t *testing.T, d *app.Deps) string {
	t.Helper()
	var buf bytes.Buffer
	avant := log.Writer()
	log.SetOutput(&buf)
	err := PreparerInstallation(context.Background(), d)
	log.SetOutput(avant)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`jeton d'installation : (\S+)`).FindStringSubmatch(buf.String())
	if m == nil {
		t.Fatalf("jeton absent du log : %q", buf.String())
	}
	return m[1]
}

func creerUtilisateur(t *testing.T, d *app.Deps, email, mdp, role string, actif bool) int64 {
	t.Helper()
	hash, err := HacherMotDePasse(mdp)
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, actif, cree_le) VALUES (?, ?, ?, ?, ?, ?)`,
		email, strings.Split(email, "@")[0], role, hash, actif, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestMotDePasse(t *testing.T) {
	hash, err := HacherMotDePasse("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=2,p=1$") {
		t.Fatalf("hash %q", hash)
	}
	if !VerifierMotDePasse(hash, "correct horse battery") {
		t.Fatal("bon mot de passe refusé")
	}
	if VerifierMotDePasse(hash, "correct horse batterie") || VerifierMotDePasse("n'importe quoi", "x") {
		t.Fatal("mauvais mot de passe accepté")
	}
}

// The setup's password follows the rule of every chosen password.
func TestInstallationPasswordRule(t *testing.T) {
	d, h := hub(t)
	jeton := jetonInstallation(t, d)
	for _, x := range []struct{ mdp, message string }{
		{strings.Repeat("a", PasswordMaxBytes+1), "Mot de passe trop long"},
		{strings.Repeat(" ", 16), "Mot de passe vide"},
		{"court", "Au moins 12 caractères"},
	} {
		f := url.Values{"jeton": {jeton}, "email": {"bruno@example.test"}, "mot_de_passe": {x.mdp}, "confirmation": {x.mdp}}
		if w := requete(h, "POST", "/setup", f); w.Code != http.StatusOK || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), x.message) {
			t.Errorf("password of %d bytes: %d", len(x.mdp), w.Code)
		}
	}
	if n, err := nombreUtilisateurs(context.Background(), d); err != nil || n != 0 {
		t.Fatalf("%d accounts", n)
	}
}

func TestInstallationJetonUnique(t *testing.T) {
	d, h := hub(t)
	jeton := jetonInstallation(t, d)

	w := requete(h, "GET", "/devices", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup" {
		t.Fatalf("GET /devices sans utilisateur : %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := requete(h, "GET", "/setup", nil); w.Code != http.StatusOK {
		t.Fatalf("GET /setup : %d", w.Code)
	}

	form := url.Values{
		"jeton":        {"mauvais-jeton"},
		"email":        {"bruno@example.test"},
		"mot_de_passe": {"un mot de passe long"},
		"confirmation": {"un mot de passe long"},
	}
	if w := requete(h, "POST", "/setup", form); w.Code != http.StatusForbidden {
		t.Fatalf("mauvais jeton : %d", w.Code)
	}

	court := url.Values{"jeton": {jeton}, "email": {"bruno@example.test"}, "mot_de_passe": {"court"}, "confirmation": {"court"}}
	if w := requete(h, "POST", "/setup", court); w.Code != http.StatusOK {
		t.Fatalf("mot de passe court : %d", w.Code)
	}
	differents := url.Values{"jeton": {jeton}, "email": {"bruno@example.test"}, "mot_de_passe": {"un mot de passe long"}, "confirmation": {"un autre mot de passe"}}
	if w := requete(h, "POST", "/setup", differents); w.Code != http.StatusOK {
		t.Fatalf("confirmation différente : %d", w.Code)
	}

	form.Set("jeton", jeton)
	w = requete(h, "POST", "/setup", form)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices" {
		t.Fatalf("installation : %d %q", w.Code, w.Header().Get("Location"))
	}
	c := cookieSession(t, w)
	// The admin has no second factor: they must register one.
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account/security" {
		t.Fatalf("GET /devices après installation : %d %q", w.Code, w.Header().Get("Location"))
	}
	var role string
	if err := d.DB.QueryRow(`SELECT role FROM utilisateurs WHERE email = 'bruno@example.test'`).Scan(&role); err != nil || role != "admin" {
		t.Fatalf("admin non créé : %q %v", role, err)
	}

	form.Set("email", "marc@example.test")
	if w := requete(h, "POST", "/setup", form); w.Code != http.StatusForbidden {
		t.Fatalf("second POST avec le même jeton : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM utilisateurs`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d utilisateurs", n)
	}
	if w := requete(h, "GET", "/devices", nil); w.Header().Get("Location") != "/login" {
		t.Fatalf("anonyme après installation : %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestPreparerInstallationAvecUtilisateur(t *testing.T) {
	d := apptest.Deps(t)
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "admin", true)
	var buf bytes.Buffer
	avant := log.Writer()
	log.SetOutput(&buf)
	err := PreparerInstallation(context.Background(), d)
	log.SetOutput(avant)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "jeton d'installation") {
		t.Fatal("jeton émis alors qu'un utilisateur existe")
	}
}

func TestConnexion(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "technicien", true)
	creerUtilisateur(t, d, "marc@example.test", "un mot de passe long", "technicien", false)

	w := requete(h, "POST", "/login", url.Values{"email": {"Lea@example.test "}, "mot_de_passe": {"un mot de passe long"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account/security" {
		t.Fatalf("bon couple : %d %q", w.Code, w.Header().Get("Location"))
	}
	c := cookieSession(t, w)
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie %+v", c)
	}
	if w := requete(h, "GET", "/account/security", nil, c); w.Code != http.StatusOK {
		t.Fatalf("GET /profile/security connecté : %d", w.Code)
	}
	var derniere *int64
	d.DB.QueryRow(`SELECT derniere_connexion FROM utilisateurs WHERE email = 'lea@example.test'`).Scan(&derniere)
	if derniere == nil {
		t.Fatal("derniere_connexion non mise à jour")
	}
	var jetonHash string
	d.DB.QueryRow(`SELECT jeton_hash FROM sessions_web`).Scan(&jetonHash)
	if jetonHash == c.Value {
		t.Fatal("jeton de session stocké en clair")
	}

	for nom, form := range map[string]url.Values{
		"mauvais mot de passe": {"email": {"lea@example.test"}, "mot_de_passe": {"un mot de passe faux"}},
		"e-mail inconnu":       {"email": {"personne@example.test"}, "mot_de_passe": {"un mot de passe long"}},
		"désactivé":            {"email": {"marc@example.test"}, "mot_de_passe": {"un mot de passe long"}},
	} {
		w := requete(h, "POST", "/login", form)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Identifiants refusés") {
			t.Errorf("%s : %d %q", nom, w.Code, w.Body.String())
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "relais_session" && c.Value != "" {
				t.Errorf("%s : cookie posé", nom)
			}
		}
	}

	w = requete(h, "POST", "/logout", nil, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("déconnexion : %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := requete(h, "GET", "/account/security", nil, c); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("session encore valide après déconnexion : %d", w.Code)
	}
}

func TestSessionExpiree(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "admin", true)
	c := cookieSession(t, requete(h, "POST", "/login", url.Values{"email": {"lea@example.test"}, "mot_de_passe": {"un mot de passe long"}}))
	if _, err := d.DB.Exec(`UPDATE sessions_web SET expire_le = ?`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("session expirée : %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestLimiteConnexion(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "admin", true)
	form := url.Values{"email": {"lea@example.test"}, "mot_de_passe": {"un mot de passe faux"}}
	for i := 1; i <= 5; i++ {
		if w := requete(h, "POST", "/login", form); w.Code != http.StatusOK {
			t.Fatalf("essai %d : %d", i, w.Code)
		}
	}
	form.Set("mot_de_passe", "un mot de passe long")
	w := requete(h, "POST", "/login", form)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("6e essai : %d", w.Code)
	}
	// The wait is known: the oldest attempt leaves the one-minute window.
	if s, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || s < 1 || s > 60 {
		t.Errorf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if !strings.Contains(w.Body.String(), "Réessayez dans 1 min") {
		t.Errorf("délai absent de la page :\n%s", w.Body.String())
	}
}

func TestOrigineRefusee(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "admin", true)
	form := url.Values{"email": {"lea@example.test"}, "mot_de_passe": {"un mot de passe long"}}
	r := httptest.NewRequest("POST", "http://relais.example.test/connexion", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://ailleurs.example.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("origine étrangère : %d", w.Code)
	}

	r = httptest.NewRequest("POST", "http://relais.example.test/connexion", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://relais.example.test")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("même origine : %d", w.Code)
	}
}

// TestConnexionAnglaisParDefaut: an anonymous user without
// Accept-Language sees the login page in English, in French if they ask
// for it.
func TestConnexionAnglaisParDefaut(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "technicien", true)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/login", nil))
	if b := w.Body.String(); !strings.Contains(b, "Sign in") || strings.Contains(b, "Se connecter") {
		t.Errorf("connexion hors de l'anglais :\n%s", b)
	}
	if b := requete(h, "GET", "/login", nil).Body.String(); !strings.Contains(b, "Se connecter") {
		t.Errorf("connexion hors du français :\n%s", b)
	}
}

// An invited account (password "!", pending invitation) costs an argon2
// computation like the others: the timing of /login does not reveal the
// invitation.
func TestInvitationEnAttenteIndiscernable(t *testing.T) {
	d, h := hub(t)
	hashLeurre() // computed outside the count
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, actif, cree_le) VALUES ('invite@example.test', 'invite', 'technicien', '!', 1, ?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "technicien", true)

	var appels atomic.Int64
	avant := calculArgon
	calculArgon = func(mdp, sel []byte, temps, memoire uint32, par uint8, n uint32) []byte {
		appels.Add(1)
		return avant(mdp, sel, temps, memoire, par, n)
	}
	t.Cleanup(func() { calculArgon = avant })

	for _, email := range []string{"invite@example.test", "lea@example.test", "personne@example.test"} {
		appels.Store(0)
		w := requete(h, "POST", "/login", url.Values{"email": {email}, "mot_de_passe": {"un mot de passe faux"}})
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Identifiants refusés") {
			t.Fatalf("%s : %d", email, w.Code)
		}
		if n := appels.Load(); n != 1 {
			t.Errorf("%s : %d calculs argon2, 1 attendu", email, n)
		}
	}
}
