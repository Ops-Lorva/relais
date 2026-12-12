package utilisateurs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/store"
)

// hubWS is hub with the authentication routes (auth.AfficherSecurite
// answers the password change with this hub's database) and /ws/test, a
// WebSocket that stays open until its request's context ends; ouvert
// receives a value when one opens.
func hubWS(t *testing.T) (d *app.Deps, h http.Handler, ouvert chan struct{}) {
	t.Helper()
	d = apptest.Deps(t)
	ouvert = make(chan struct{}, 4)
	mux := http.NewServeMux()
	auth.Monter(mux, d)
	Register(mux, d)
	mux.HandleFunc("GET /ws/test", func(w http.ResponseWriter, r *http.Request) {
		ouvert <- struct{}{}
		<-r.Context().Done()
	})
	return d, auth.Middleware(d, mux), ouvert
}

// ouvrirWS opens /ws/test with cookie c; the returned channel closes when
// the WebSocket ends.
func ouvrirWS(t *testing.T, h http.Handler, ouvert <-chan struct{}, c *http.Cookie) <-chan struct{} {
	t.Helper()
	fini := make(chan struct{})
	go func() {
		defer close(fini)
		r := httptest.NewRequest("GET", "/ws/test", nil)
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.AddCookie(c)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	select {
	case <-ouvert:
	case <-fini:
		t.Fatal("WebSocket refused")
	}
	return fini
}

// fermeVite fails unless fini closes at once, well before the WebSockets'
// tick of activity would close it.
func fermeVite(t *testing.T, fini <-chan struct{}, quoi string) {
	t.Helper()
	select {
	case <-fini:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s: WebSocket still open", quoi)
	}
}

// autreSession opens a second session of account id and returns its
// cookie.
func autreSession(t *testing.T, d *app.Deps, id int64, jeton string) *http.Cookie {
	t.Helper()
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat) VALUES (?, ?, ?, ?, 'ok')`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: "relais_session", Value: jeton}
}

// TestPasswordChangeEndsWebSockets: changing one's password ends at once
// the WebSockets of the account's other sessions.
func TestPasswordChangeEndsWebSockets(t *testing.T) {
	d, h, ouvert := hubWS(t)
	id, c := compte(t, d, "Bruno", "technicien")
	hash, _ := auth.HacherMotDePasse("mot de passe initial")
	d.DB.Exec(`UPDATE utilisateurs SET mdp_hash = ? WHERE id = ?`, hash, id)
	fini := ouvrirWS(t, h, ouvert, autreSession(t, d, id, "autre"))
	w := requete(h, "POST", "/profile/password", url.Values{"ancien": {"mot de passe initial"}, "nouveau": {"nouveau mot de passe"},
		"confirmation": {"nouveau mot de passe"}}, c)
	if w.Code != http.StatusOK {
		t.Fatalf("password change: %d", w.Code)
	}
	fermeVite(t, fini, "password change")
}

// TestPasswordResetEndsWebSockets: a reset by link ends at once the
// WebSockets of the account's sessions.
func TestPasswordResetEndsWebSockets(t *testing.T) {
	d, h, ouvert := hubWS(t)
	id, c := compte(t, d, "Bruno", "technicien")
	hash, _ := auth.HacherMotDePasse("mot de passe initial")
	d.DB.Exec(`UPDATE utilisateurs SET mdp_hash = ? WHERE id = ?`, hash, id)
	if err := notifications.EcrireSMTP(context.Background(), d, &app.Utilisateur{ID: id, Nom: "Bruno"},
		notifications.ConfigSMTP{Hote: "smtp.example.test", Port: 587, Securite: "starttls", Expediteur: "relais@example.test"}); err != nil {
		t.Fatal(err)
	}
	d.Cfg.URLPublique = "https://relais.example.test"
	if _, err := d.DB.Exec(`INSERT INTO password_resets (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		store.HashJeton("lien"), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	fini := ouvrirWS(t, h, ouvert, c)
	w := requete(h, "POST", "/login/reset/lien", url.Values{"mot_de_passe": {"nouveau mot de passe"}, "confirmation": {"nouveau mot de passe"}}, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("reset: %d", w.Code)
	}
	fermeVite(t, fini, "reset by link")
}
