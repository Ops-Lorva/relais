package notifications

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// pages returns a test hub (see banc) with the pages mounted.
func pages(t *testing.T) (*app.Deps, *http.ServeMux) {
	t.Helper()
	d := banc(t)
	mux := http.NewServeMux()
	Register(mux, d)
	// The "Mes notifications par mail" card lives in Mon compte ›
	// Préférences (utilisateurs package); here, alone.
	mux.HandleFunc("GET /test/preferences", func(w http.ResponseWriter, r *http.Request) {
		c, err := CarteAbonnements(r, d)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(c))
	})
	return d, mux
}

// avecEmail returns a copy of u with its address, like the session.
func avecEmail(u *app.Utilisateur) *app.Utilisateur {
	c := *u
	c.Email = strings.ToLower(u.Nom) + "@example.test"
	if u == lea {
		c.Email = "lea@example.test"
	}
	return &c
}

func requete(mux *http.ServeMux, methode, chemin string, f url.Values, u *app.Utilisateur) *httptest.ResponseRecorder {
	return requeteEn(mux, methode, chemin, f, u, "fr")
}

// requeteEn: requete for a user whose account is in langue.
func requeteEn(mux *http.ServeMux, methode, chemin string, f url.Values, u *app.Utilisateur, langue string) *httptest.ResponseRecorder {
	var r *http.Request
	if f != nil {
		r = httptest.NewRequest(methode, chemin, strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(methode, chemin, nil)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, avecEmail(u)), langue))
	return w
}

func formSMTP(hote, port, mdp string) url.Values {
	return url.Values{"hote": {hote}, "port": {port}, "securite": {"starttls"},
		"identifiant": {"relais"}, "mot_de_passe": {mdp}, "expediteur": {"relais@example.test"}}
}

// TestSMTPMotDePasseJamaisReaffiche: the recorded SMTP password never
// appears in the page; an empty field leaves it unchanged.
func TestSMTPMotDePasseJamaisReaffiche(t *testing.T) {
	d, mux := pages(t)
	const mdp = "mot-de-passe-tres-secret"
	if w := requete(mux, "POST", "/settings/notifications", formSMTP("smtp.example.test", "587", mdp), bruno); w.Code != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d\n%s", w.Code, w.Body)
	}
	w := requete(mux, "GET", "/settings/notifications", nil, bruno)
	if w.Code != http.StatusOK {
		t.Fatalf("page : %d", w.Code)
	}
	b := w.Body.String()
	if strings.Contains(b, mdp) {
		t.Error("mot de passe SMTP réaffiché")
	}
	if !strings.Contains(b, "smtp.example.test") || !strings.Contains(b, "défini") {
		t.Errorf("page sans l'hôte ni « défini » :\n%s", b)
	}
	if w := requete(mux, "POST", "/settings/notifications", formSMTP("smtp2.example.test", "465", ""), bruno); w.Code != http.StatusSeeOther {
		t.Fatalf("modification : %d\n%s", w.Code, w.Body)
	}
	c, err := LireSMTP(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	if c.MotDePasse != mdp || c.Hote != "smtp2.example.test" || c.Port != 465 {
		t.Errorf("configuration : %+v", c)
	}
	if w := requete(mux, "POST", "/settings/notifications", formSMTP("smtp.example.test", "0", ""), bruno); w.Code != http.StatusBadRequest {
		t.Errorf("port 0 : %d", w.Code)
	}
}

// TestTestMailAffichesErreur: the test mail goes to the logged-in admin's
// address; a failure is displayed on the page.
func TestTestMailAffichesErreur(t *testing.T) {
	d, mux := pages(t)
	f := nouveauFauxSMTP(t, false)
	configurerSMTP(t, d, f)
	w := requete(mux, "POST", "/settings/notifications/test-mail", url.Values{}, bruno)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "bruno@example.test") {
		t.Fatalf("test réussi : %d\n%s", w.Code, w.Body)
	}
	if m := f.attendre(t); !strings.Contains(m.A, "bruno@example.test") {
		t.Errorf("destinataire : %v", m.A)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if err := EcrireSMTP(context.Background(), d, bruno, ConfigSMTP{Hote: "127.0.0.1", Port: port, Securite: "aucune", Expediteur: "relais@example.test"}); err != nil {
		t.Fatal(err)
	}
	w = requete(mux, "POST", "/settings/notifications/test-mail", url.Values{}, bruno)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Échec") {
		t.Errorf("test en échec : %d\n%s", w.Code, w.Body)
	}
}

var reSecret = regexp.MustCompile(`data-secret>([0-9a-f]{64})<`)

// TestWebhookSecretUneFois: a json target's secret is only displayed at
// creation; the URL is never redisplayed.
func TestWebhookSecretUneFois(t *testing.T) {
	d, mux := pages(t)
	const cible = "https://hooks.example.test/relais/jeton-secret"
	f := url.Values{"nom": {"Supervision"}, "type": {"json"}, "langue": {"en"}, "url": {cible},
		"evenements": {string(evenements.BoitierHorsLigne), string(evenements.BoitierAppaire)}}
	w := requete(mux, "POST", "/settings/notifications/webhooks", f, bruno)
	if w.Code != http.StatusOK {
		t.Fatalf("création : %d\n%s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("page du secret mise en cache")
	}
	m := reSecret.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatalf("secret absent :\n%s", w.Body)
	}
	ws, err := ListerWebhooks(context.Background(), d)
	if err != nil || len(ws) != 1 || len(ws[0].Evenements) != 2 {
		t.Fatalf("webhooks : %+v, %v", ws, err)
	}
	b := requete(mux, "GET", "/settings/notifications", nil, bruno).Body.String()
	if strings.Contains(b, m[1]) {
		t.Error("secret réaffiché")
	}
	if strings.Contains(b, cible) || strings.Contains(w.Body.String(), cible) {
		t.Error("URL de webhook réaffichée")
	}
	if !strings.Contains(b, "Supervision") {
		t.Error("webhook absent de la page")
	}

	// Modification without a URL: the URL stays, the events change.
	id := strconv.FormatInt(ws[0].ID, 10)
	w = requete(mux, "POST", "/settings/notifications/webhooks/"+id,
		url.Values{"nom": {"Supervision"}, "langue": {"fr"}, "url": {""}, "evenements": {string(evenements.BoitierRevoque)}}, bruno)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("modification : %d\n%s", w.Code, w.Body)
	}
	c, err := lireCible(context.Background(), d, ws[0].ID)
	if err != nil || c.url != cible || c.Langue != "fr" || len(c.Evenements) != 1 {
		t.Errorf("cible modifiée : %+v, %v", c, err)
	}
	if w := requete(mux, "POST", "/settings/notifications/webhooks/"+id+"/disable", url.Values{}, bruno); w.Code != http.StatusSeeOther {
		t.Fatalf("désactivation : %d", w.Code)
	}
	if ws, _ := ListerWebhooks(context.Background(), d); ws[0].Actif {
		t.Error("webhook encore actif")
	}
	if w := requete(mux, "POST", "/settings/notifications/webhooks/"+id+"/enable", url.Values{}, bruno); w.Code != http.StatusSeeOther {
		t.Fatalf("réactivation : %d", w.Code)
	}
	if ws, _ := ListerWebhooks(context.Background(), d); !ws[0].Actif {
		t.Error("webhook resté inactif")
	}
	if w := requete(mux, "POST", "/settings/notifications/webhooks/999/disable", url.Values{}, bruno); w.Code != http.StatusNotFound {
		t.Errorf("webhook inconnu : %d", w.Code)
	}
	f.Set("url", "http://hooks.example.test/")
	if w := requete(mux, "POST", "/settings/notifications/webhooks", f, bruno); w.Code != http.StatusBadRequest {
		t.Errorf("URL http : %d", w.Code)
	}
}

// TestTesterWebhookPage: the test button sends to the target and displays
// the result.
func TestTesterWebhookPage(t *testing.T) {
	d, mux := pages(t)
	r, srv := nouveauRecepteur(t, http.StatusInternalServerError)
	id := strconv.FormatInt(webhook(t, d, "Interne", "json", srv.URL, evenements.BoitierAppaire), 10)
	w := requete(mux, "POST", "/settings/notifications/webhooks/"+id+"/test", url.Values{}, bruno)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Échec") {
		t.Errorf("test en échec : %d\n%s", w.Code, w.Body)
	}
	r.mu.Lock()
	r.code = http.StatusNoContent
	r.mu.Unlock()
	w = requete(mux, "POST", "/settings/notifications/webhooks/"+id+"/test", url.Values{}, bruno)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Message de test envoyé") {
		t.Errorf("test réussi : %d\n%s", w.Code, w.Body)
	}
	if r.nombre() != 2 {
		t.Errorf("%d envois reçus", r.nombre())
	}
}

// TestAbonnementsTechnicien: a technician only sees and checks the events
// of their audience.
func TestAbonnementsTechnicien(t *testing.T) {
	d, mux := pages(t)
	b := requete(mux, "GET", "/test/preferences", nil, lea).Body.String()
	if !strings.Contains(b, `value="boitier.hors_ligne"`) {
		t.Errorf("événement de site absent :\n%s", b)
	}
	if strings.Contains(b, `value="boitier.appaire"`) || strings.Contains(b, `value="tunnel.renumerote"`) {
		t.Error("événement d'admin proposé à un technicien")
	}
	f := url.Values{"evenements": {string(evenements.TerminalOuvert), string(evenements.BoitierAppaire)}}
	if w := requete(mux, "POST", "/profile/notifications", f, lea); w.Code != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM abonnements WHERE utilisateur_id = 2 AND evenement = 'boitier.appaire'`); n != 0 {
		t.Error("abonnement d'admin enregistré pour un technicien")
	}
	ab, err := Abonnements(context.Background(), d, lea)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range ab {
		if veut := a.Type == evenements.TerminalOuvert || a.Obligatoire; a.Actif != veut {
			t.Errorf("%s : actif %v", a.Type, a.Actif)
		}
	}
	if b := requete(mux, "GET", "/test/preferences", nil, bruno).Body.String(); !strings.Contains(b, `value="boitier.appaire"`) {
		t.Error("événement d'admin absent pour un admin")
	}
}

// TestObligatoireNonDecochable: the mandatory event is checked and greyed
// out, and stays active even absent from the form.
func TestObligatoireNonDecochable(t *testing.T) {
	d, mux := pages(t)
	b := requete(mux, "GET", "/test/preferences", nil, lea).Body.String()
	if !regexp.MustCompile(`value="compte\.securite"[^>]*\bchecked\b[^>]*\bdisabled\b`).MatchString(b) {
		t.Errorf("compte.securite ni coché ni grisé :\n%s", b)
	}
	if w := requete(mux, "POST", "/profile/notifications", url.Values{}, lea); w.Code != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d", w.Code)
	}
	ab, err := Abonnements(context.Background(), d, lea)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range ab {
		if a.Type == evenements.CompteSecurite && !a.Actif {
			t.Error("compte.securite décoché")
		}
	}
}

// TestPagesAdminSeulement: a technician reaches no route of
// /settings/notifications.
func TestPagesAdminSeulement(t *testing.T) {
	d, mux := pages(t)
	id := strconv.FormatInt(webhook(t, d, "Discord", "discord", "https://discord.example.test/api/webhooks/1", evenements.BoitierAppaire), 10)
	for _, c := range []struct{ methode, chemin string }{
		{"GET", "/settings/notifications"},
		{"POST", "/settings/notifications"},
		{"POST", "/settings/notifications/test-mail"},
		{"POST", "/settings/notifications/webhooks"},
		{"POST", "/settings/notifications/webhooks/" + id},
		{"POST", "/settings/notifications/webhooks/" + id + "/disable"},
		{"POST", "/settings/notifications/webhooks/" + id + "/enable"},
		{"POST", "/settings/notifications/webhooks/" + id + "/test"},
	} {
		var f url.Values
		if c.methode == "POST" {
			f = formSMTP("smtp.example.test", "587", "x")
		}
		if w := requete(mux, c.methode, c.chemin, f, lea); w.Code != http.StatusForbidden {
			t.Errorf("%s %s : %d", c.methode, c.chemin, w.Code)
		}
	}
	if ws, _ := ListerWebhooks(context.Background(), d); !ws[0].Actif || ws[0].Nom != "Discord" {
		t.Error("webhook modifié par un technicien")
	}
	if SMTPConfigure(context.Background(), d) {
		t.Error("SMTP configuré par un technicien")
	}
}

// TestEvenementsTraduits: each event of the catalog has its label, its
// subject and its text.
func TestEvenementsTraduits(t *testing.T) {
	for _, d := range evenements.Catalogue {
		for _, cle := range []string{
			"notifications.events." + string(d.Type),
			"notifications.event." + string(d.Type) + ".subject",
			"notifications.event." + string(d.Type) + ".text",
		} {
			if !i18n.Connue(cle) {
				t.Errorf("clé %q inconnue", cle)
			}
		}
	}
}

// TestHeldBackTranslated: the count of events a box's budget held back
// (internal/techniciens) has its label.
func TestHeldBackTranslated(t *testing.T) {
	for _, langue := range []string{"en", "fr", "es"} {
		if l := i18n.T(langue, "notifications.detail.held_back"); l == "notifications.detail.held_back" {
			t.Errorf("%s: no label", langue)
		}
	}
}

// TestWebhookLangueDuCreateur: the form no longer offers a language; the
// target takes its creator's, frozen at creation.
func TestWebhookLangueDuCreateur(t *testing.T) {
	d, mux := pages(t)
	if corps := requete(mux, "GET", "/settings/notifications", nil, bruno).Body.String(); strings.Contains(corps, `name="langue"`) {
		t.Error("formulaire avec une langue")
	}
	f := url.Values{"nom": {"Chat"}, "type": {"discord"}, "langue": {"fr"}, "url": {"https://discord.example.test/api/webhooks/1/x"},
		"evenements": {string(evenements.BoitierHorsLigne)}}
	if w := requeteEn(mux, "POST", "/settings/notifications/webhooks", f, bruno, "es"); w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d\n%s", w.Code, w.Body)
	}
	ws, err := ListerWebhooks(context.Background(), d)
	if err != nil || len(ws) != 1 || ws[0].Langue != "es" {
		t.Fatalf("webhooks : %+v, %v", ws, err)
	}
}

// TestWebhookExistantGardeSaLangue: modifying a target keeps its
// language, whatever the admin's or the field sent.
func TestWebhookExistantGardeSaLangue(t *testing.T) {
	d, mux := pages(t)
	id, _, err := AjouterWebhook(context.Background(), d, bruno, Webhook{Nom: "Chat", Type: "discord", Langue: "en", Actif: true}, "https://discord.example.test/api/webhooks/1/x", "")
	if err != nil {
		t.Fatal(err)
	}
	if corps := requete(mux, "GET", "/settings/notifications", nil, bruno).Body.String(); strings.Contains(corps, `name="langue"`) {
		t.Error("cible avec une langue modifiable")
	}
	w := requeteEn(mux, "POST", "/settings/notifications/webhooks/"+strconv.FormatInt(id, 10),
		url.Values{"nom": {"Chat 2"}, "langue": {"fr"}, "evenements": {string(evenements.BoitierRevoque)}}, bruno, "es")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("modification : %d\n%s", w.Code, w.Body)
	}
	c, err := lireCible(context.Background(), d, id)
	if err != nil || c.Nom != "Chat 2" || c.Langue != "en" {
		t.Fatalf("cible : %+v, %v", c.Webhook, err)
	}
}

// TestWebhookFiche: the webhooks are a table; each target has its sheet
// (target, events) and creation has its page.
func TestWebhookFiche(t *testing.T) {
	d, mux := pages(t)
	const cible = "https://hooks.example.test/relais/jeton-secret"
	id := strconv.FormatInt(webhook(t, d, "Supervision", "json", cible, evenements.BoitierAppaire), 10)
	b := requete(mux, "GET", "/settings/notifications", nil, bruno).Body.String()
	for _, m := range []string{"<h1>Réglages</h1>", `class="on" href="/settings/notifications"`, "<h2>Serveur de mail", "<h2>Webhooks",
		`<a class="rl" href="/settings/notifications/` + id + `">Supervision</a>`, `href="/settings/notifications/new"`, `<span class="lab2">Port</span>`,
		`<span class="grp">Authentification</span>`, `formaction="/settings/notifications/test-mail"`} {
		if !strings.Contains(b, m) {
			t.Errorf("liste sans %q", m)
		}
	}
	if strings.Contains(b, `name="evenements"`) {
		t.Error("formulaires des webhooks encore dans la liste")
	}
	b = requete(mux, "GET", "/settings/notifications/"+id, nil, bruno).Body.String()
	for _, m := range []string{`<a href="/settings/notifications">Notifications</a> / Supervision`, "<h2>Cible", "<h2>Événements",
		`action="/settings/notifications/webhooks/` + id + `"`, `value="Supervision"`, `name="secret"`,
		`value="boitier.appaire" checked`, `formaction="/settings/notifications/webhooks/` + id + `/test"`,
		`formaction="/settings/notifications/webhooks/` + id + `/disable"`} {
		if !strings.Contains(b, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if strings.Contains(b, cible) {
		t.Error("URL de la cible affichée")
	}
	b = requete(mux, "GET", "/settings/notifications/new", nil, bruno).Body.String()
	for _, m := range []string{"Nouveau webhook", `action="/settings/notifications/webhooks"`, `name="type"`, `name="url"`, `name="evenements"`} {
		if !strings.Contains(b, m) {
			t.Errorf("création sans %q", m)
		}
	}
	for _, p := range []string{"/settings/notifications/999", "/settings/notifications/x"} {
		if w := requete(mux, "GET", p, nil, bruno); w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", p, w.Code)
		}
	}
	for _, p := range []string{"/settings/notifications/new", "/settings/notifications/" + id} {
		if w := requete(mux, "GET", p, nil, lea); w.Code != http.StatusForbidden {
			t.Errorf("technicienne %s : %d", p, w.Code)
		}
	}
	// A refusal redisplays the sheet, with what was entered.
	w := requete(mux, "POST", "/settings/notifications/webhooks", url.Values{"nom": {"Autre"}, "type": {"json"}, "url": {"http://x.example.test/"}}, bruno)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Nouveau webhook") || !strings.Contains(w.Body.String(), `value="Autre"`) {
		t.Errorf("refus : %d", w.Code)
	}
}

// TestWebhookSansLangue: neither the creation nor the sheet offer a language.
func TestWebhookSansLangue(t *testing.T) {
	d, mux := pages(t)
	id := strconv.FormatInt(webhook(t, d, "Chat", "discord", "https://discord.example.test/api/webhooks/1/x", evenements.BoitierAppaire), 10)
	for _, p := range []string{"/settings/notifications", "/settings/notifications/new", "/settings/notifications/" + id} {
		if b := requete(mux, "GET", p, nil, bruno).Body.String(); strings.Contains(b, `name="langue"`) {
			t.Errorf("%s : champ langue", p)
		}
	}
}

// TestProfilNotificationsRedirige: the old page leads to Préférences;
// saving brings back there.
func TestProfilNotificationsRedirige(t *testing.T) {
	_, mux := pages(t)
	w := requete(mux, "GET", "/profile/notifications", nil, lea)
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/account/preferences" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	w = requete(mux, "POST", "/profile/notifications", url.Values{"evenements": {"boitier.hors_ligne"}}, lea)
	if w.Header().Get("Location") != "/account/preferences" {
		t.Errorf("après enregistrement : %q", w.Header().Get("Location"))
	}
}
