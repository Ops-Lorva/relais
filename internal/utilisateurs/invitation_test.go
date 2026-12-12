package utilisateurs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/store"
)

var reLien = regexp.MustCompile(`/invite/([A-Za-z0-9_-]{43})`)

// inviter creates Léa's account through the form and returns its id and
// the token of the displayed link (no SMTP configured).
func inviter(t *testing.T, d *app.Deps, h http.Handler, admin *http.Cookie) (int64, string) {
	t.Helper()
	w := requete(h, "POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@exemple.fr"}, "role": {"technicien"},
		"acces": {"tous"}, "langue": {"es"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	m := reLien.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatal("lien d'invitation non affiché")
	}
	return entier(t, d, `SELECT id FROM utilisateurs WHERE email = 'lea@exemple.fr'`), m[1]
}

func accepter(h http.Handler, jeton, mdp, confirmation string) *http.Response {
	w := requete(h, "POST", "/invite/"+jeton, url.Values{"mot_de_passe": {mdp}, "confirmation": {confirmation}}, nil)
	return w.Result()
}

func TestLienAfficheSansSMTP(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	id, jeton := inviter(t, d, h, admin)

	var hash, langue string
	if err := d.DB.QueryRow(`SELECT mdp_hash, langue FROM utilisateurs WHERE id = ?`, id).Scan(&hash, &langue); err != nil {
		t.Fatal(err)
	}
	if hash != "!" || langue != "fr" { // the admin's, not the sent field
		t.Fatalf("mdp_hash %q langue %q", hash, langue)
	}
	expire := entier(t, d, `SELECT expire_le FROM invitations WHERE jeton_hash = ? AND utilisateur_id = ?`, store.HashJeton(jeton), id)
	if attendu := time.Now().Add(72 * time.Hour).Unix(); expire < attendu-60 || expire > attendu+60 {
		t.Fatalf("expire_le %d", expire)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM invitations WHERE jeton_hash = ?`, jeton); n != 0 {
		t.Fatal("jeton stocké en clair")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0`, jeton); n != 0 {
		t.Fatal("jeton au journal")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM envois`); n != 0 {
		t.Fatalf("%d envois sans SMTP", n)
	}
	// Only once: the list no longer shows it.
	if w := requete(h, "GET", "/settings/users", nil, admin); strings.Contains(w.Body.String(), jeton) {
		t.Fatal("lien réaffiché")
	}
}

func TestInvitationParMail(t *testing.T) {
	d, h := hub(t)
	bruno, admin := compteEleve(t, d, "Bruno", "admin")
	if err := notifications.EcrireSMTP(context.Background(), d, &app.Utilisateur{ID: bruno, Nom: "Bruno"},
		notifications.ConfigSMTP{Hote: "smtp.example.test", Port: 587, Securite: "starttls", Expediteur: "relais@example.test"}); err != nil {
		t.Fatal(err)
	}
	d.Cfg.URLPublique = "https://relais.example.test"
	w := requete(h, "POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if reLien.MatchString(w.Body.String()) {
		t.Fatal("lien affiché alors que le mail part")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM envois WHERE canal = 'mail' AND evenement = 'invitation'`); n != 1 {
		t.Fatalf("%d envois", n)
	}
}

// A mailed invitation link is built on RELAIS_PUBLIC_URL only, never on
// the request's Host: without a public URL, nothing is mailed and the
// link, on the host the admin uses, is shown to the admin.
func TestInvitationMailPublicURLOnly(t *testing.T) {
	d, h := hub(t)
	bruno, admin := compteEleve(t, d, "Bruno", "admin")
	if err := notifications.EcrireSMTP(context.Background(), d, &app.Utilisateur{ID: bruno, Nom: "Bruno"},
		notifications.ConfigSMTP{Hote: "smtp.example.test", Port: 587, Securite: "starttls", Expediteur: "relais@example.test"}); err != nil {
		t.Fatal(err)
	}
	inviterDepuis := func(email, host string) *httptest.ResponseRecorder {
		form := url.Values{"nom": {"Léa"}, "email": {email}, "role": {"technicien"}, "acces": {"tous"}}
		r := httptest.NewRequest("POST", "/users", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Host = host
		r.AddCookie(admin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := inviterDepuis("lea@exemple.fr", "attacker.example.net")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "http://attacker.example.net/invite/") {
		t.Fatalf("without a public URL: %d, link not shown", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM envois WHERE canal = 'mail'`); n != 0 {
		t.Fatalf("%d mails without a public URL", n)
	}
	d.Cfg.URLPublique = "https://relais.example.test/"
	w = inviterDepuis("marc@exemple.fr", "attacker.example.net")
	if w.Code != http.StatusOK || reLien.MatchString(w.Body.String()) {
		t.Fatalf("with a public URL: %d, link shown", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM envois WHERE canal = 'mail' AND evenement = 'invitation'`); n != 1 {
		t.Fatalf("%d mails with a public URL", n)
	}
}

func TestInvitationUsageUnique(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	id, jeton := inviter(t, d, h, admin)

	w := requete(h, "GET", "/invite/"+jeton, nil, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Léa") {
		t.Fatalf("page d'invitation : %d", w.Code)
	}
	if r := accepter(h, jeton, "un mot de passe assez long", "autre chose encore"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("confirmation différente : %d", r.StatusCode)
	}
	if r := accepter(h, jeton, "court", "court"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("mot de passe court : %d", r.StatusCode)
	}
	for _, mdp := range []string{strings.Repeat("a", 1025), strings.Repeat(" ", 14)} {
		if r := accepter(h, jeton, mdp, mdp); r.StatusCode != http.StatusBadRequest {
			t.Fatalf("password of %d bytes: %d", len(mdp), r.StatusCode)
		}
	}
	r := accepter(h, jeton, "un mot de passe assez long", "un mot de passe assez long")
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/account/security" {
		t.Fatalf("acceptation : %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	var hash string
	if err := d.DB.QueryRow(`SELECT mdp_hash FROM utilisateurs WHERE id = ?`, id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !auth.VerifierMotDePasse(hash, "un mot de passe assez long") {
		t.Fatal("mot de passe non fixé")
	}
	if w := requete(h, "GET", "/invite/"+jeton, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("second affichage : %d", w.Code)
	}
	if r := accepter(h, jeton, "un autre mot de passe long", "un autre mot de passe long"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("seconde acceptation : %d", r.StatusCode)
	}
	if err := d.DB.QueryRow(`SELECT mdp_hash FROM utilisateurs WHERE id = ?`, id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !auth.VerifierMotDePasse(hash, "un mot de passe assez long") {
		t.Fatal("mot de passe changé par un lien déjà servi")
	}
}

func TestInvitationExpiree(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	_, jeton := inviter(t, d, h, admin)
	if _, err := d.DB.Exec(`UPDATE invitations SET expire_le = ?`, time.Now().Unix()-1); err != nil {
		t.Fatal(err)
	}
	if w := requete(h, "GET", "/invite/"+jeton, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("affichage : %d", w.Code)
	}
	if r := accepter(h, jeton, "un mot de passe assez long", "un mot de passe assez long"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("acceptation : %d", r.StatusCode)
	}
}

func TestInvitationRenvoyee(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	id, ancien := inviter(t, d, h, admin)

	w := requete(h, "POST", "/users/"+strconv.FormatInt(id, 10)+"/invite", url.Values{}, admin)
	m := reLien.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m == nil || m[1] == ancien {
		t.Fatalf("renvoi : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM invitations WHERE jeton_hash = ? AND annulee_le IS NOT NULL`, store.HashJeton(ancien)); n != 1 {
		t.Fatal("ancienne invitation non annulée")
	}
	if r := accepter(h, ancien, "un mot de passe assez long", "un mot de passe assez long"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("ancien lien : %d", r.StatusCode)
	}
	if r := accepter(h, m[1], "un mot de passe assez long", "un mot de passe assez long"); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("nouveau lien : %d", r.StatusCode)
	}
	// An account that already has its password is not invited again.
	if w := requete(h, "POST", "/users/"+strconv.FormatInt(id, 10)+"/invite", url.Values{}, admin); w.Code != http.StatusConflict {
		t.Fatalf("renvoi après acceptation : %d", w.Code)
	}
}

func TestInviteDoitInscrire2FA(t *testing.T) {
	d, h := hub(t)
	bruno, admin := compteEleve(t, d, "Bruno", "admin")
	id, jeton := inviter(t, d, h, admin)
	recus := make(chan evenements.Evenement, 4)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })

	r := accepter(h, jeton, "un mot de passe assez long", "un mot de passe assez long")
	var session *http.Cookie
	for _, c := range r.Cookies() {
		if c.Name == "relais_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatal("pas de session ouverte")
	}
	var etat string
	if err := d.DB.QueryRow(`SELECT etat FROM sessions_web WHERE jeton_hash = ?`, store.HashJeton(session.Value)).Scan(&etat); err != nil {
		t.Fatal(err)
	}
	if etat != "inscription" {
		t.Fatalf("état %q", etat)
	}
	for _, chemin := range []string{"/account/field", "/settings/users", "/audit"} {
		if w := requete(h, "GET", chemin, nil, session); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account/security" {
			t.Fatalf("%s : %d %q", chemin, w.Code, w.Header().Get("Location"))
		}
	}
	select {
	case e := <-recus:
		if e.Type != evenements.UtilisateurCree || e.SujetID == nil || *e.SujetID != id {
			t.Fatalf("événement %+v", e)
		}
		// The author is the admin who invited, not the invitee.
		if e.ActeurID == nil || *e.ActeurID != bruno || e.Acteur != "Bruno" {
			t.Fatalf("author %v %q, want the inviting admin", e.ActeurID, e.Acteur)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("utilisateur.cree non publié")
	}
}

func TestMotDePasseInviteRefuseAvantAcceptation(t *testing.T) {
	d := hubAvecConnexion(t)
	_, admin := compteEleve(t, d.d, "Bruno", "admin")
	inviter(t, d.d, d.h, admin)
	for _, mdp := range []string{"", "!", "un mot de passe assez long"} {
		w := requete(d.h, "POST", "/login", url.Values{"email": {"lea@exemple.fr"}, "mot_de_passe": {mdp}}, nil)
		if w.Code == http.StatusSeeOther {
			t.Fatalf("connexion acceptée avec %q", mdp)
		}
	}
}

func TestDesactivationAnnuleInvitation(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	id, jeton := inviter(t, d, h, admin)
	recus := make(chan evenements.Evenement, 4)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })

	requete(h, "POST", "/users/"+strconv.FormatInt(id, 10)+"/disable", url.Values{}, admin)
	requete(h, "POST", "/users/"+strconv.FormatInt(id, 10)+"/enable", url.Values{}, admin)
	if w := requete(h, "GET", "/invite/"+jeton, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("lien après désactivation : %d", w.Code)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.UtilisateurDesactive || e.SujetID == nil || *e.SujetID != id {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("utilisateur.desactive non publié")
	}
}

type banc struct {
	d *app.Deps
	h http.Handler
}

// hubAvecConnexion also mounts the authentication routes (/login).
func hubAvecConnexion(t *testing.T) banc {
	t.Helper()
	d, _ := hub(t)
	mux := http.NewServeMux()
	auth.Monter(mux, d)
	Register(mux, d)
	return banc{d, auth.Middleware(d, mux)}
}

// TestInvitationEnHTTPSurIP: hub served over http on an IP, without
// Sec-Fetch-Site; the page must let the browser send its Origin
// (no-referrer replaces it with null, refused), and null stays refused.
func TestInvitationEnHTTPSurIP(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	_, jeton := inviter(t, d, h, admin)

	if rp := requete(h, "GET", "/invite/"+jeton, nil, nil).Header().Get("Referrer-Policy"); rp != "same-origin" {
		t.Fatalf("Referrer-Policy %q", rp)
	}
	poster := func(origine string) int {
		form := url.Values{"mot_de_passe": {"un mot de passe assez long"}, "confirmation": {"un mot de passe assez long"}}
		r := httptest.NewRequest("POST", "http://10.42.0.5/invite/"+jeton, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origine)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := poster("null"); c != http.StatusForbidden {
		t.Fatalf("Origin null : %d", c)
	}
	if c := poster("http://10.42.0.5"); c != http.StatusSeeOther {
		t.Fatalf("même origine : %d", c)
	}
}
