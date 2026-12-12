package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/utilisateurs"
)

// queuedMail is a mail waiting in the sending queue, payload opened.
type queuedMail struct {
	Cible, Evenement string
	A                string `json:"a"`
	Sujet            string `json:"sujet"`
	Texte            string `json:"texte"`
	HTML             string `json:"html"`
}

// queuedMails returns the mails of the queue, oldest first.
func queuedMails(t *testing.T, d *app.Deps) []queuedMail {
	t.Helper()
	rows, err := d.DB.Query(`SELECT cible, evenement, charge FROM envois WHERE canal = 'mail' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []queuedMail
	for rows.Next() {
		var m queuedMail
		var charge []byte
		if err := rows.Scan(&m.Cible, &m.Evenement, &charge); err != nil {
			t.Fatal(err)
		}
		clair, err := d.Cles.Ouvrir(charge)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(clair, &m); err != nil {
			t.Fatal(err)
		}
		l = append(l, m)
	}
	return l
}

// withSMTP configures a mail server on the hub.
func withSMTP(t *testing.T, d *app.Deps) {
	t.Helper()
	if err := notifications.EcrireSMTP(context.Background(), d, &app.Utilisateur{ID: 1, Nom: "Admin"},
		notifications.ConfigSMTP{Hote: "smtp.example.test", Port: 587, Securite: "starttls", Expediteur: "relais@example.test"}); err != nil {
		t.Fatal(err)
	}
}

var reResetLink = regexp.MustCompile(`https://relais\.example\.test(/login/reset/[A-Za-z0-9_-]+)`)

// resetHub is clientHub with a mail server, real passwords for the admin
// (1) and the client (30), a second factor for the client, a disabled
// technician (2) and an account whose invitation is pending (40). ask
// posts the forgot form from address ip and waits for its sending.
func resetHub(t *testing.T) (*app.Deps, http.Handler, func(methode, chemin string, form url.Values, compte int64) *httptest.ResponseRecorder, func(email, ip string) *httptest.ResponseRecorder) {
	t.Helper()
	d, envoyer := clientHub(t)
	withSMTP(t, d)
	d.Cfg.URLPublique = "https://relais.example.test/"
	hash, err := auth.HacherMotDePasse("old password, long enough")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE utilisateurs SET mdp_hash = ? WHERE id IN (1, 30)`,
		`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id = 2`,
		`INSERT INTO totp (utilisateur_id, nom, secret, cree_le, confirme_le) VALUES (30, 'app', x'00', 1, 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (40, 'pending@example.test', 'Pending', 'technicien', 0, '!', 1)`,
	} {
		args := []any{}
		if strings.Contains(q, "?") {
			args = append(args, hash)
		}
		if _, err := d.DB.Exec(q, args...); err != nil {
			t.Fatal(q, err)
		}
	}
	h := Nouveau(d, passerelle.New(d))
	ask := func(email, ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/login/forgot", strings.NewReader(url.Values{"email": {email}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = ip + ":40000"
		w := servir(h, r)
		utilisateurs.WaitPasswordResets()
		return w
	}
	return d, h, envoyer, ask
}

// resetLink returns the path of the reset link of the last mail sent to
// email.
func resetLink(t *testing.T, d *app.Deps, email string) string {
	t.Helper()
	var lien string
	for _, m := range queuedMails(t, d) {
		if m.A == email && m.Evenement == "password_reset" {
			x := reResetLink.FindStringSubmatch(m.Texte)
			if x == nil {
				t.Fatalf("reset mail without a link: %q", m.Texte)
			}
			lien = x[1]
		}
	}
	if lien == "" {
		t.Fatalf("no reset mail for %s", email)
	}
	return lien
}

// Without a mail server: no link on the login page, every route 404.
func TestPasswordResetNeedsSMTP(t *testing.T) {
	_, envoyer := clientHub(t)
	if c := envoyer("GET", "/login", nil, 0).Body.String(); strings.Contains(c, "/login/forgot") {
		t.Error("forgot link without SMTP")
	}
	for _, x := range []struct{ methode, chemin string }{
		{"GET", "/login/forgot"}, {"POST", "/login/forgot"}, {"GET", "/login/reset/abc"}, {"POST", "/login/reset/abc"},
	} {
		if w := envoyer(x.methode, x.chemin, url.Values{"email": {"admin@example.test"}}, 0); w.Code != http.StatusNotFound {
			t.Errorf("%s %s without SMTP: %d", x.methode, x.chemin, w.Code)
		}
	}
}

// The link is built on RELAIS_PUBLIC_URL only: without it, nothing is
// offered even with a mail server; a forged Host never reaches the mail.
func TestPasswordResetPublicURLOnly(t *testing.T) {
	d, h, _, ask := resetHub(t)
	r := httptest.NewRequest("POST", "/login/forgot", strings.NewReader(url.Values{"email": {"admin@example.test"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "attacker.example.net"
	if w := servir(h, r); w.Code != http.StatusOK {
		t.Fatalf("forged Host: %d", w.Code)
	}
	utilisateurs.WaitPasswordResets()
	mails := queuedMails(t, d)
	if len(mails) != 1 || strings.Contains(mails[0].Texte+mails[0].HTML, "attacker") || !reResetLink.MatchString(mails[0].Texte) {
		t.Fatalf("mail of a forged Host: %+v", mails)
	}
	d.Cfg.URLPublique = ""
	for _, x := range []struct{ methode, chemin string }{
		{"GET", "/login/forgot"}, {"POST", "/login/forgot"}, {"GET", "/login/reset/abc"}, {"POST", "/login/reset/abc"},
	} {
		r := httptest.NewRequest(x.methode, x.chemin, strings.NewReader(url.Values{"email": {"admin@example.test"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if w := servir(h, r); w.Code != http.StatusNotFound {
			t.Errorf("%s %s without a public URL: %d", x.methode, x.chemin, w.Code)
		}
	}
	if c := servir(h, httptest.NewRequest("GET", "/login", nil)).Body.String(); strings.Contains(c, "/login/forgot") {
		t.Error("forgot link without a public URL")
	}
	ask("admin@example.test", "192.0.2.9")
	if n := len(queuedMails(t, d)); n != 1 {
		t.Errorf("%d mails without a public URL", n)
	}
}

// The answer says nothing of the account: same status and same page for
// an active account, a disabled one, a pending invitation and an unknown
// address; only the active account gets a mail, in its language.
func TestPasswordResetNoEnumeration(t *testing.T) {
	d, _, envoyer, ask := resetHub(t)
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if c := envoyer("GET", "/login", nil, 0).Body.String(); !strings.Contains(c, `href="/login/forgot"`) {
		t.Error("no forgot link on the login page")
	}
	if w := envoyer("GET", "/login/forgot", nil, 0); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="email"`) {
		t.Errorf("forgot page: %d", w.Code)
	}
	var reference string
	for k, email := range []string{"admin@example.test", "tech@example.test", "pending@example.test", "nobody@example.test", " Admin@Example.test "} {
		w := ask(email, "192.0.2."+string(rune('1'+k)))
		if w.Code != http.StatusOK || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d, cookies %v", email, w.Code, w.Result().Cookies())
		}
		corps := strings.ReplaceAll(w.Body.String(), strings.TrimSpace(email), "")
		if reference == "" {
			reference = corps
		} else if corps != reference {
			t.Errorf("%s: another page than for an active account", email)
		}
	}
	mails := queuedMails(t, d)
	if len(mails) != 2 {
		t.Fatalf("%d mails, want 2 (the active account, twice)", len(mails))
	}
	for _, m := range mails {
		if m.A != "admin@example.test" || m.Evenement != "password_reset" || m.Cible != "utilisateur:1" {
			t.Errorf("mail to %s (%s, %s)", m.A, m.Evenement, m.Cible)
		}
	}
	m := mails[1]
	if m.Sujet != "Reset your Relais password" || !reResetLink.MatchString(m.Texte) || !strings.Contains(m.Texte, "1 hour") ||
		!strings.Contains(m.HTML, "Choose a new password") || !reResetLink.MatchString(m.HTML) {
		t.Errorf("English reset mail: %q\n%q", m.Sujet, m.Texte)
	}
	// Tokens are stored hashed, one live per account.
	lien := resetLink(t, d, "admin@example.test")
	jeton := strings.TrimPrefix(lien, "/login/reset/")
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM password_resets WHERE token_hash = ?`, jeton).Scan(&n)
	if n != 0 {
		t.Error("token stored in clear")
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM password_resets WHERE token_hash = ?`, store.HashJeton(jeton)).Scan(&n)
	if n != 1 {
		t.Error("token not stored hashed")
	}
	// Two requests, two live links: a new one does not cancel the first.
	d.DB.QueryRow(`SELECT COUNT(*) FROM password_resets WHERE user_id = 1 AND used_at IS NULL AND cancelled_at IS NULL`).Scan(&n)
	if n != 2 {
		t.Errorf("%d live tokens, want 2", n)
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM password_resets WHERE user_id IN (2, 40)`).Scan(&n)
	if n != 0 {
		t.Error("token for a disabled account or a pending invitation")
	}
}

// The whole path for a client account: the link chooses a new password
// without opening a session, closes the account's sessions and
// elevations, serves once, and the second factor is still asked.
func TestPasswordResetClientAccount(t *testing.T) {
	d, h, envoyer, ask := resetHub(t)
	recus := make(chan evenements.Evenement, 32)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	if _, err := d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES ('e', ?, 1, ?)`,
		store.HashJeton("jeton-30"), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	ask("client@example.test", "192.0.2.1")
	mails := queuedMails(t, d)
	if len(mails) != 1 || mails[0].Sujet != "Réinitialisez votre mot de passe Relais" {
		t.Fatalf("client reset mail: %+v", mails)
	}
	lien := resetLink(t, d, "client@example.test")
	w := envoyer("GET", lien, nil, 0)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="mot_de_passe"`) || len(w.Result().Cookies()) != 0 {
		t.Fatalf("reset page: %d", w.Code)
	}
	for _, f := range []url.Values{
		{"mot_de_passe": {"short"}, "confirmation": {"short"}},
		{"mot_de_passe": {"a new password, long"}, "confirmation": {"something else entirely"}},
		{"mot_de_passe": {strings.Repeat("a", 1025)}, "confirmation": {strings.Repeat("a", 1025)}},
		{"mot_de_passe": {strings.Repeat(" ", 14)}, "confirmation": {strings.Repeat(" ", 14)}},
	} {
		if w := envoyer("POST", lien, f, 0); w.Code != http.StatusBadRequest {
			t.Errorf("invalid password accepted: %d", w.Code)
		}
	}
	w = envoyer("POST", lien, url.Values{"mot_de_passe": {"a new password, long"}, "confirmation": {"a new password, long"}}, 0)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login?reset=1" || len(w.Result().Cookies()) != 0 {
		t.Fatalf("reset: %d %q cookies %v", w.Code, w.Header().Get("Location"), w.Result().Cookies())
	}
	if c := envoyer("GET", "/login?reset=1", nil, 0).Body.String(); !strings.Contains(c, "badge ok") {
		t.Error("no confirmation on the login page")
	}
	var hash string
	d.DB.QueryRow(`SELECT mdp_hash FROM utilisateurs WHERE id = 30`).Scan(&hash)
	if !auth.VerifierMotDePasse(hash, "a new password, long") {
		t.Fatal("password not changed")
	}
	// Sessions and elevations of the account closed; the others' kept.
	if w := envoyer("GET", "/sites", nil, 30); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("client session still open: %d", w.Code)
	}
	if w := envoyer("GET", "/sites", nil, 1); w.Code != http.StatusOK {
		t.Errorf("admin session closed: %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM elevations WHERE expire_le > ?`, time.Now().Unix()).Scan(&n)
	if n != 0 {
		t.Error("elevation still open")
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.password_reset' AND acteur_id = 30 AND detail = 'client@example.test'`).Scan(&n)
	if n != 1 {
		t.Error("reset not in the journal")
	}
	limite := time.After(2 * time.Second)
	for vu := false; !vu; {
		select {
		case e := <-recus:
			vu = e.Type == evenements.CompteSecurite && e.SujetID != nil && *e.SujetID == 30 && e.Detail["action"] == "password_reset"
		case <-limite:
			t.Fatal("no account security event")
		}
	}
	// Single use.
	for _, m := range []string{"GET", "POST"} {
		if w := envoyer(m, lien, url.Values{"mot_de_passe": {"yet another password"}, "confirmation": {"yet another password"}}, 0); w.Code != http.StatusNotFound {
			t.Errorf("%s on a used link: %d", m, w.Code)
		}
	}
	// The second factor is still asked, the factor kept.
	r := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"email": {"client@example.test"}, "mot_de_passe": {"a new password, long"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := servir(h, r); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login/verify" {
		t.Errorf("login after reset: %d %q", w.Code, w.Header().Get("Location"))
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM totp WHERE utilisateur_id = 30 AND retire_le IS NULL`).Scan(&n)
	if n != 1 {
		t.Error("second factor removed")
	}
}

// A new request keeps the previous link alive, so that a third party
// asking for the victim's address cannot kill the link just received;
// using one link cancels every other one; an expired link serves no
// more; a disabled account no longer uses a link it got before.
func TestPasswordResetExpiryAndReplacement(t *testing.T) {
	d, _, envoyer, ask := resetHub(t)
	ok := url.Values{"mot_de_passe": {"a new password, long"}, "confirmation": {"a new password, long"}}
	var liens []string
	for k := 0; k < 3; k++ {
		ask("admin@example.test", "192.0.2."+string(rune('1'+k)))
		liens = append(liens, resetLink(t, d, "admin@example.test"))
	}
	premier, second, troisieme := liens[0], liens[1], liens[2]
	if premier == second || second == troisieme {
		t.Fatal("same link twice")
	}
	if w := envoyer("GET", premier, nil, 0); w.Code != http.StatusOK {
		t.Errorf("first link after later requests: %d", w.Code)
	}
	var expire, cree int64
	hashSecond := store.HashJeton(strings.TrimPrefix(second, "/login/reset/"))
	d.DB.QueryRow(`SELECT created_at, expires_at FROM password_resets WHERE token_hash = ?`, hashSecond).Scan(&cree, &expire)
	if expire-cree != 3600 {
		t.Errorf("link valid %d s", expire-cree)
	}
	if _, err := d.DB.Exec(`UPDATE password_resets SET expires_at = ? WHERE token_hash = ?`, time.Now().Unix()-1, hashSecond); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("POST", second, ok, 0); w.Code != http.StatusNotFound {
		t.Errorf("expired link: %d", w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("POST", troisieme, ok, 0); w.Code != http.StatusNotFound {
		t.Errorf("link of a disabled account: %d", w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("POST", premier, ok, 0); w.Code != http.StatusSeeOther {
		t.Fatalf("first link after later requests: %d", w.Code)
	}
	if w := envoyer("GET", troisieme, nil, 0); w.Code != http.StatusNotFound {
		t.Errorf("other link after a use: %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM password_resets WHERE user_id = 1 AND used_at IS NULL AND cancelled_at IS NULL AND expires_at > ?`, time.Now().Unix()).Scan(&n)
	if n != 0 {
		t.Errorf("%d live tokens after a use", n)
	}
}

// The live links of an account stay bounded by the quota even when the
// in-memory limiter forgot the requests (a restart of the hub).
func TestPasswordResetLiveLinksBounded(t *testing.T) {
	d, _, _, ask := resetHub(t)
	maintenant := time.Now().Unix()
	for k := 0; k < 3; k++ {
		if _, err := d.DB.Exec(`INSERT INTO password_resets (token_hash, user_id, created_at, expires_at) VALUES (?, 1, ?, ?)`,
			store.HashJeton("before restart "+string(rune('a'+k))), maintenant, maintenant+3600); err != nil {
			t.Fatal(err)
		}
	}
	if w := ask("admin@example.test", "192.0.2.1"); w.Code != http.StatusOK {
		t.Fatalf("request: %d", w.Code)
	}
	if n := len(queuedMails(t, d)); n != 0 {
		t.Errorf("%d mails beyond the live links' bound", n)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM password_resets WHERE user_id = 1 AND used_at IS NULL AND cancelled_at IS NULL AND expires_at > ?`, maintenant).Scan(&n)
	if n != 3 {
		t.Errorf("%d live links, want 3", n)
	}
}

// Per address, the login's limiter; per target address, a few requests
// an hour, beyond which nothing is sent and the answer stays the same.
func TestPasswordResetRateLimit(t *testing.T) {
	d, _, _, ask := resetHub(t)
	for k := 0; k < 5; k++ {
		if w := ask("nobody@example.test", "198.51.100.7"); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", k, w.Code)
		}
	}
	if w := ask("nobody@example.test", "198.51.100.7"); w.Code != http.StatusTooManyRequests {
		t.Errorf("6th request from one address: %d", w.Code)
	}
	var reference string
	for k := 0; k < 5; k++ {
		w := ask("admin@example.test", "203.0.113."+string(rune('1'+k)))
		if w.Code != http.StatusOK {
			t.Fatalf("request %d for one account: %d", k, w.Code)
		}
		if reference == "" {
			reference = w.Body.String()
		} else if w.Body.String() != reference {
			t.Error("the limit shows in the answer")
		}
	}
	if n := len(queuedMails(t, d)); n != 3 {
		t.Errorf("%d mails for one account, want 3", n)
	}
}

// Changing the password from the account closes the account's other
// sessions and their elevations, keeps the current one, cancels the live
// reset links and publishes the account's security event (its mail), as
// a reset does.
func TestPasswordChangeClosesOtherSessions(t *testing.T) {
	d, h, envoyer, ask := resetHub(t)
	recus := make(chan evenements.Evenement, 32)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	maintenant := time.Now()
	for _, q := range []string{
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat) VALUES ('` + store.HashJeton("other-1") + `', 1, 1, ?, 'ok')`,
		`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES ('e1', '` + store.HashJeton("other-1") + `', 1, ?)`,
		`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES ('e2', '` + store.HashJeton("jeton-1") + `', 1, ?)`,
	} {
		if _, err := d.DB.Exec(q, maintenant.Add(time.Hour).Unix()); err != nil {
			t.Fatal(q, err)
		}
	}
	ask("admin@example.test", "192.0.2.1")
	lien := resetLink(t, d, "admin@example.test")
	w := envoyer("POST", "/profile/password", url.Values{"ancien": {"old password, long enough"}, "nouveau": {"a new password, long"},
		"confirmation": {"a new password, long"}}, 1)
	if w.Code != http.StatusOK {
		t.Fatalf("password change: %d", w.Code)
	}
	if w := envoyer("GET", "/sites", nil, 1); w.Code != http.StatusOK {
		t.Errorf("current session closed: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/sites", nil)
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: "other-1"})
	if w := servir(h, r); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("other session still open: %d", w.Code)
	}
	if w := envoyer("GET", "/sites", nil, 30); w.Code != http.StatusOK {
		t.Errorf("another account's session closed: %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM elevations WHERE expire_le > ? AND jeton_hash = 'e1'`, time.Now().Unix()).Scan(&n)
	if n != 0 {
		t.Error("other session's elevation still open")
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM elevations WHERE expire_le > ? AND jeton_hash = 'e2'`, time.Now().Unix()).Scan(&n)
	if n != 1 {
		t.Error("current session's elevation closed")
	}
	if w := envoyer("GET", lien, nil, 0); w.Code != http.StatusNotFound {
		t.Errorf("reset link after a password change: %d", w.Code)
	}
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.password_changed' AND acteur_id = 1`).Scan(&n)
	if n != 1 {
		t.Error("change not in the journal")
	}
	limite := time.After(2 * time.Second)
	for vu := false; !vu; {
		select {
		case e := <-recus:
			vu = e.Type == evenements.CompteSecurite && e.SujetID != nil && *e.SujetID == 1 && e.Detail["action"] == "password_changed"
		case <-limite:
			t.Fatal("no account security event")
		}
	}
	// The security mail names the action in each language.
	for _, l := range i18n.Langues {
		if cle := "notifications.value.action.password_changed"; i18n.T(l, cle) == cle {
			t.Errorf("action untranslated in %s", l)
		}
	}
}
