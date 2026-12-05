package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
)

const origineHub = "https://relais.example.com"

const mdpTest = "un mot de passe long"

// codeTOTP calcule le code TOTP (SHA-1, 6 chiffres, 30 s) du secret base32
// à l'instant quand.
func codeTOTP(t *testing.T, secret string, quand time.Time) string {
	t.Helper()
	cle, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	var compteur [8]byte
	binary.BigEndian.PutUint64(compteur[:], uint64(quand.Unix()/30))
	m := hmac.New(sha1.New, cle)
	m.Write(compteur[:])
	h := m.Sum(nil)
	o := h[len(h)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(h[o:o+4])&0x7fffffff)%1_000_000)
}

// codeSuivant avance l'horloge du paquet de 30 s et rend le code TOTP de
// ce nouvel instant : chaque appel donne un pas encore jamais utilisé.
func codeSuivant(t *testing.T, secret string) string {
	t.Helper()
	avancer(t, 30*time.Second)
	return codeTOTP(t, secret, horloge())
}

// avancer décale l'horloge du paquet ; elle est remise à la fin du test.
func avancer(t *testing.T, de time.Duration) {
	t.Helper()
	avant := horloge
	decale := horloge().Sub(time.Now()) + de
	horloge = func() time.Time { return time.Now().Add(decale) }
	t.Cleanup(func() { horloge = avant })
}

// totpPour inscrit et confirme un TOTP pour l'utilisateur et rend son
// secret base32.
func totpPour(t *testing.T, d *app.Deps, id int64) string {
	t.Helper()
	u := &app.Utilisateur{ID: id, Email: "x@example.test"}
	tid, secret, _, _, err := deuxfa.CommencerTOTP(context.Background(), d, u, "téléphone")
	if err != nil {
		t.Fatal(err)
	}
	if err := deuxfa.ConfirmerTOTP(context.Background(), d, id, tid, codeTOTP(t, secret, time.Now())); err != nil {
		t.Fatal(err)
	}
	return secret
}

// passkeyPour inscrit la passkey de a pour l'utilisateur.
func passkeyPour(t *testing.T, d *app.Deps, id int64, a *authentificateur) {
	t.Helper()
	w, err := deuxfa.NouveauWebAuthn(d.Cfg)
	if err != nil || w == nil {
		t.Fatalf("NouveauWebAuthn : %v", err)
	}
	u := &app.Utilisateur{ID: id}
	options, defi, err := w.CommencerInscription(context.Background(), d, u, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.TerminerInscription(context.Background(), d, u, "test", defi, "portable", a.creer(options)); err != nil {
		t.Fatal(err)
	}
}

// json poste corps en JSON (avec les en-têtes donnés) et rend la réponse.
func requeteJSON(h http.Handler, chemin string, corps any, entetes map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var b io.Reader = strings.NewReader("")
	if corps != nil {
		j, _ := json.Marshal(corps)
		b = bytes.NewReader(j)
	}
	r := httptest.NewRequest("POST", chemin, b)
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	for k, v := range entetes {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// websocket demande /ws/terminal comme un navigateur, chemin compris.
func websocket(h http.Handler, chemin string, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", chemin, nil)
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// defiPasskey lit {defi, options} d'une réponse d'options.
func defiPasskey(t *testing.T, w *httptest.ResponseRecorder) (string, []byte) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("options : %d %s", w.Code, w.Body.String())
	}
	var o struct {
		Defi    string          `json:"defi"`
		Options json.RawMessage `json:"options"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &o); err != nil || o.Defi == "" {
		t.Fatalf("options %s : %v", w.Body.String(), err)
	}
	return o.Defi, o.Options
}

// etatSession lit l'état et le facteur de la session du cookie.
func etatSession(t *testing.T, d *app.Deps, c *http.Cookie) (etat, facteur string) {
	t.Helper()
	var f *string
	if err := d.DB.QueryRow(`SELECT etat, facteur FROM sessions_web WHERE jeton_hash = ?`, store.HashJeton(c.Value)).Scan(&etat, &f); err != nil {
		t.Fatal(err)
	}
	if f != nil {
		facteur = *f
	}
	return etat, facteur
}

// connecterMdp poste le mot de passe et rend la redirection et le cookie.
func connecterMdp(t *testing.T, h http.Handler, email string) (string, *http.Cookie) {
	t.Helper()
	w := requete(h, "POST", "/login", url.Values{"email": {email}, "mot_de_passe": {mdpTest}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("connexion de %s : %d", email, w.Code)
	}
	return w.Header().Get("Location"), cookieSession(t, w)
}

// connecteTOTP crée un compte avec un TOTP, le connecte jusqu'au bout et
// rend son id, son secret et le cookie de la session ok.
func connecteTOTP(t *testing.T, d *app.Deps, h http.Handler, email string) (int64, string, *http.Cookie) {
	t.Helper()
	id := creerUtilisateur(t, d, email, mdpTest, "technicien", true)
	secret := totpPour(t, d, id)
	loc, c := connecterMdp(t, h, email)
	if loc != "/login/verify" {
		t.Fatalf("après le mot de passe : %q", loc)
	}
	w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices" {
		t.Fatalf("second facteur : %d %q", w.Code, w.Header().Get("Location"))
	}
	suivre(c, w)
	return id, secret, c
}

func TestConnexionAvecTOTP(t *testing.T) {
	d, h := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	secret := totpPour(t, d, id)

	loc, c := connecterMdp(t, h, "lea@example.test")
	if loc != "/login/verify" {
		t.Fatalf("après le mot de passe : %q", loc)
	}
	if e, _ := etatSession(t, d, c); e != "deuxfa" {
		t.Fatalf("état %q", e)
	}
	if w := requete(h, "GET", "/login/verify", nil, c); w.Code != http.StatusOK {
		t.Fatalf("page de vérification : %d", w.Code)
	}
	if w := requete(h, "POST", "/login/verify", url.Values{"code": {"000000"}}, c); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Code refusé") {
		t.Fatalf("mauvais code : %d %s", w.Code, w.Body.String())
	}
	w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices" {
		t.Fatalf("bon code : %d %q", w.Code, w.Header().Get("Location"))
	}
	suivre(c, w)
	if e, f := etatSession(t, d, c); e != "ok" || f != "totp" {
		t.Fatalf("état %q facteur %q", e, f)
	}
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusOK {
		t.Fatalf("GET /devices : %d", w.Code)
	}
}

func TestConnexionPasskeySeule(t *testing.T) {
	d, h := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	a := nouvelAuthentificateur(t, origineHub)
	passkeyPour(t, d, id, a)

	if b := requete(h, "GET", "/login", nil).Body.String(); !strings.Contains(b, "data-passkey") {
		t.Fatalf("bouton passkey absent :\n%s", b)
	}
	defi, options := defiPasskey(t, requeteJSON(h, "/login/passkey/options", nil, nil))
	w := requeteJSON(h, "/login/passkey", map[string]any{"defi": defi, "reponse": json.RawMessage(a.signer(options))}, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"/devices"`) {
		t.Fatalf("connexion par passkey : %d %s", w.Code, w.Body.String())
	}
	c := cookieSession(t, w)
	if e, f := etatSession(t, d, c); e != "ok" || f != "passkey" {
		t.Fatalf("état %q facteur %q", e, f)
	}
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusOK {
		t.Fatalf("GET /devices : %d", w.Code)
	}
	// Une réponse rejouée n'ouvre pas de session.
	if w := requeteJSON(h, "/login/passkey", map[string]any{"defi": defi, "reponse": json.RawMessage(a.signer(options))}, nil); w.Code == http.StatusOK {
		t.Fatal("défi rejoué accepté")
	}
}

func TestSessionIncompleteBloquee(t *testing.T) {
	d, h := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	totpPour(t, d, id)
	creerUtilisateur(t, d, "marc@example.test", mdpTest, "technicien", true)

	_, deux := connecterMdp(t, h, "lea@example.test")
	_, insc := connecterMdp(t, h, "marc@example.test")
	for _, c := range []struct {
		nom     string
		cookie  *http.Cookie
		cible   string
		permise string
	}{{"deuxfa", deux, "/login/verify", "/login/verify"}, {"inscription", insc, "/account/security", "/account/security"}} {
		for _, chemin := range []string{"/devices", "/settings", "/account/security", "/login/verify", "/auth/elevate"} {
			if chemin == c.permise {
				continue
			}
			w := requete(h, "GET", chemin, nil, c.cookie)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != c.cible {
				t.Errorf("%s : GET %s : %d %q", c.nom, chemin, w.Code, w.Header().Get("Location"))
			}
		}
		if w := websocket(h, "/ws/terminal?device=1&port=console1", c.cookie); w.Code != http.StatusUnauthorized {
			t.Errorf("%s : /ws/terminal : %d", c.nom, w.Code)
		}
		if w := requeteJSON(h, "/api/test", nil, nil, c.cookie); w.Code != http.StatusUnauthorized {
			t.Errorf("%s : /api/test : %d", c.nom, w.Code)
		}
		if w := requeteJSON(h, "/auth/elevate", nil, nil, c.cookie); w.Code != http.StatusUnauthorized {
			t.Errorf("%s : POST /auth/elevate : %d", c.nom, w.Code)
		}
		if w := requete(h, "GET", c.permise, nil, c.cookie); w.Code != http.StatusOK {
			t.Errorf("%s : %s : %d", c.nom, c.permise, w.Code)
		}
	}
}

var (
	reSecret   = regexp.MustCompile(`data-secret="([A-Z2-7]+)"`)
	reConfirme = regexp.MustCompile(`action="(/profile/security/totp/\d+/confirm)"`)
	reCode     = regexp.MustCompile(`\b[2-9A-HJ-NP-Z]{5}-[2-9A-HJ-NP-Z]{5}\b`)
)

// inscrireTOTP inscrit un TOTP par les pages de /profile/security et rend
// la réponse de la confirmation et le secret. elevation est le jeton à
// présenter, ou "".
func inscrireTOTP(t *testing.T, h http.Handler, c *http.Cookie, elevation string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	f := url.Values{"nom": {"téléphone"}}
	if elevation != "" {
		f.Set("elevation", elevation)
	}
	w := requete(h, "POST", "/profile/security/totp", f, c)
	s, a := reSecret.FindStringSubmatch(w.Body.String()), reConfirme.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || s == nil || a == nil {
		t.Fatalf("début d'inscription TOTP : %d\n%s", w.Code, w.Body.String())
	}
	// La confirmation suit l'heure réelle (deuxfa.ConfirmerTOTP).
	w = requete(h, "POST", a[1], url.Values{"code": {codeTOTP(t, s[1], time.Now())}}, c)
	suivre(c, w)
	return w, s[1]
}

// suivre reporte dans c le nouveau jeton de session posé par w, s'il y en
// a un, comme le ferait le navigateur.
func suivre(c *http.Cookie, w *httptest.ResponseRecorder) {
	for _, n := range w.Result().Cookies() {
		if n.Name == "relais_session" && n.Value != "" {
			c.Value = n.Value
		}
	}
}

func TestInscriptionForcee(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	loc, c := connecterMdp(t, h, "lea@example.test")
	if loc != "/account/security" {
		t.Fatalf("après le mot de passe : %q", loc)
	}
	if e, _ := etatSession(t, d, c); e != "inscription" {
		t.Fatalf("état %q", e)
	}
	if w := requete(h, "GET", "/devices", nil, c); w.Header().Get("Location") != "/account/security" {
		t.Fatalf("GET /devices en inscription : %d %q", w.Code, w.Header().Get("Location"))
	}
	w, _ := inscrireTOTP(t, h, c, "")
	if w.Code != http.StatusOK || len(reCode.FindAllString(w.Body.String(), -1)) != 10 {
		t.Fatalf("codes de secours après l'inscription : %d\n%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `href="/devices"`) {
		t.Fatalf("lien après les codes, hors installation :\n%s", w.Body.String())
	}
	if e, f := etatSession(t, d, c); e != "ok" || f != "totp" {
		t.Fatalf("état %q facteur %q", e, f)
	}
	if w := requete(h, "GET", "/devices", nil, c); w.Code != http.StatusOK {
		t.Fatalf("GET /devices après l'inscription : %d", w.Code)
	}
}

func TestCodesAffichesUneFois(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	_, c := connecterMdp(t, h, "lea@example.test")
	w, _ := inscrireTOTP(t, h, c, "")
	codes := reCode.FindAllString(w.Body.String(), -1)
	if len(codes) != 10 {
		t.Fatalf("%d codes", len(codes))
	}
	b := requete(h, "GET", "/account/security", nil, c).Body.String()
	for _, code := range codes {
		if strings.Contains(b, code) {
			t.Fatalf("code %s réaffiché", code)
		}
	}
	// Régénérer les codes exige l'élévation.
	if w := requete(h, "POST", "/profile/security/recovery-codes", url.Values{}, c); w.Code != http.StatusForbidden {
		t.Fatalf("régénération sans élévation : %d", w.Code)
	}
}

func TestCodeSecoursConnexion(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	_, c := connecterMdp(t, h, "lea@example.test")
	w, _ := inscrireTOTP(t, h, c, "")
	code := reCode.FindAllString(w.Body.String(), -1)[3]
	saisie := strings.ToLower(strings.ReplaceAll(code, "-", ""))

	_, c = connecterMdp(t, h, "lea@example.test")
	w = requete(h, "POST", "/login/verify", url.Values{"code": {saisie}}, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices" {
		t.Fatalf("code de secours : %d %q", w.Code, w.Header().Get("Location"))
	}
	suivre(c, w)
	if e, f := etatSession(t, d, c); e != "ok" || f != "secours" {
		t.Fatalf("état %q facteur %q", e, f)
	}
	_, c = connecterMdp(t, h, "lea@example.test")
	if w := requete(h, "POST", "/login/verify", url.Values{"code": {code}}, c); w.Code != http.StatusOK {
		t.Fatalf("code de secours réutilisé : %d %q", w.Code, w.Header().Get("Location"))
	}
	if e, _ := etatSession(t, d, c); e != "deuxfa" {
		t.Fatalf("état %q", e)
	}
}

func TestEchecsRepetes(t *testing.T) {
	d, h := hub(t)
	recus := make(chan evenements.Evenement, 16)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	secret := totpPour(t, d, id)
	_, c := connecterMdp(t, h, "lea@example.test")
	for i := 1; i <= 5; i++ {
		if w := requete(h, "POST", "/login/verify", url.Values{"code": {"000000"}}, c); w.Code != http.StatusOK {
			t.Fatalf("échec %d : %d", i, w.Code)
		}
	}
	if w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c); w.Code != http.StatusTooManyRequests {
		t.Fatalf("bon code après 5 échecs : %d", w.Code)
	}
	// Le blocage vaut pour le compte, d'où qu'il vienne.
	_, autre := connecterMdp(t, h, "lea@example.test")
	r := httptest.NewRequest("POST", "/login/verify", strings.NewReader(url.Values{"code": {codeSuivant(t, secret)}}.Encode()))
	r.RemoteAddr = "198.51.100.7:4000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(autre)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("autre adresse : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.2fa_failures' AND acteur_id = ?`, id).Scan(&n)
	if n != 1 {
		t.Fatalf("%d lignes de journal", n)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.ConnexionEchecs || e.SujetID == nil || *e.SujetID != id {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connexion.echecs non publié")
	}
	// Quinze minutes plus tard, le compte est débloqué.
	avancer(t, 15*time.Minute)
	if w := requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("après le blocage : %d", w.Code)
	}
}

// Passer de « deuxfa » ou « inscription » à « ok » change le jeton de
// session : un jeton fixé avant la connexion ne vaut rien après.
func TestJetonRenouveleALaCompletion(t *testing.T) {
	d, h := hub(t)
	id := creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	secret := totpPour(t, d, id)
	creerUtilisateur(t, d, "marc@example.test", mdpTest, "technicien", true)

	verifier := func(nom string, ancien *http.Cookie, w *httptest.ResponseRecorder) {
		t.Helper()
		nouveau := cookieSession(t, w)
		if nouveau.Value == ancien.Value {
			t.Fatalf("%s : jeton inchangé", nom)
		}
		if w := requete(h, "GET", "/devices", nil, ancien); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s : ancien jeton encore valide : %d %q", nom, w.Code, w.Header().Get("Location"))
		}
		if w := requete(h, "GET", "/devices", nil, nouveau); w.Code != http.StatusOK {
			t.Errorf("%s : nouveau jeton refusé : %d", nom, w.Code)
		}
	}

	_, c := connecterMdp(t, h, "lea@example.test")
	verifier("second facteur", c, requete(h, "POST", "/login/verify", url.Values{"code": {codeSuivant(t, secret)}}, c))

	_, c = connecterMdp(t, h, "marc@example.test")
	ancien := *c
	w, _ := inscrireTOTP(t, h, c, "")
	verifier("inscription", &ancien, w)
}
