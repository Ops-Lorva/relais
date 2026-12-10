package clirequests

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

// web is the bench behind the hub's authentication, a TOTP session for
// Lea (the key's owner), Bruno (admin) and Marc (technician of another
// site).
type web struct {
	*bench
	h       http.Handler
	cookies map[int64]*http.Cookie
	marc    int64
}

func newWeb(t *testing.T) *web {
	t.Helper()
	w := &web{bench: newBench(t), cookies: map[int64]*http.Cookie{}}
	w.marc = w.exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le, tous_sites) VALUES ('marc@example.test', 'Marc', 'technicien', 'x', 1, 0)`)
	mux := http.NewServeMux()
	Register(mux, w.d)
	w.h = auth.Middleware(w.d, mux)
	for _, id := range []int64{w.user, w.other, w.marc} {
		token := "session-" + strconv.FormatInt(id, 10)
		w.exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
			store.HashJeton(token), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix())
		w.cookies[id] = &http.Cookie{Name: "relais_session", Value: token}
	}
	return w
}

// elevate returns a valid elevation token for user's session.
func (w *web) elevate(user int64) string {
	token := "elevation-" + w.cookies[user].Value
	w.exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(token), store.HashJeton(w.cookies[user].Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix())
	return token
}

func (w *web) do(method, path string, form url.Values, user int64) *httptest.ResponseRecorder {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(w.cookies[user])
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec
}

func noHelpParagraph(t *testing.T, page, body string) {
	t.Helper()
	if strings.Contains(body, `<p class="muted">`) {
		t.Errorf(`%s: <p class="muted"> on the page`, page)
	}
	if strings.Contains(body, "clirequests.") {
		t.Errorf("%s: untranslated key:\n%s", page, body)
	}
}

// TestRequestPages: the list and the request page show the scrubbed
// commands with the class and the reason of each line, the target, the
// key and its owner, the purpose as the AI's text; never a value typed
// by the AI.
func TestRequestPages(t *testing.T) {
	w := newWeb(t)
	r, err := Submit(t.Context(), w.d, w.owner(), Submission{APIKeyID: w.key, SiteID: w.site, EquipmentID: w.equip,
		Commands: []string{"show clock", "conf t", "username x secret 0 hunter2-Lw", "end"}, Purpose: "<b>rename</b> the admin"})
	if err != nil {
		t.Fatal(err)
	}
	list := w.do("GET", "/activity/requests", nil, w.user)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `/activity/requests/`+r.ID) || !strings.Contains(list.Body.String(), "sw-core") {
		t.Fatalf("list %d:\n%s", list.Code, list.Body)
	}
	noHelpParagraph(t, "list", list.Body.String())
	page := w.do("GET", "/activity/requests/"+r.ID, nil, w.user)
	body := page.Body.String()
	if page.Code != http.StatusOK {
		t.Fatalf("page %d:\n%s", page.Code, body)
	}
	noHelpParagraph(t, "page", body)
	for _, m := range []string{"username x secret 0 ●●●●", "show clock", "Mode configuration", "Lecture seule", "Approbation",
		"sw-core", "10.0.0.2", "Relais-04", "Clinique Nord", "switches", "Laptop", "Lea", "&lt;b&gt;rename&lt;/b&gt; the admin",
		`href="/sites/` + strconv.FormatInt(w.site, 10) + `/equipment/` + strconv.FormatInt(w.equip, 10) + `"`,
		`action="/activity/requests/` + r.ID + `/approve" data-elevation`, `action="/activity/requests/` + r.ID + `/refuse"`} {
		if !strings.Contains(body, m) {
			t.Errorf("page without %q", m)
		}
	}
	if strings.Contains(body+list.Body.String(), "hunter2-Lw") {
		t.Fatal("a value typed by the AI on a page")
	}
}

// TestRequestPageSecrets: a request with a line printing secrets is
// marked "output may contain secrets"; another is not.
func TestRequestPageSecrets(t *testing.T) {
	w := newWeb(t)
	for cmd, want := range map[string]bool{"show snmp community": true, "show clock": false} {
		r, err := Submit(t.Context(), w.d, w.owner(), Submission{APIKeyID: w.key, SiteID: w.site, EquipmentID: w.equip, Commands: []string{cmd}})
		if err != nil {
			t.Fatal(err)
		}
		body := w.do("GET", "/activity/requests/"+r.ID, nil, w.user).Body.String()
		if got := strings.Contains(body, "La sortie peut contenir des secrets"); got != want {
			t.Errorf("%q: secrets mark %v, want %v", cmd, got, want)
		}
	}
}

// TestRequestPagesRights: without the site, or without ssh.declare, a
// request is not found; the list holds only the requests one may decide.
func TestRequestPagesRights(t *testing.T) {
	w := newWeb(t)
	r := w.mustSubmit("conf t", "end")
	path := "/activity/requests/" + r.ID
	if c := w.do("GET", path, nil, w.marc).Code; c != http.StatusNotFound {
		t.Fatalf("Marc, page: %d", c)
	}
	if c := w.do("POST", path+"/approve", url.Values{"elevation": {w.elevate(w.marc)}}, w.marc).Code; c != http.StatusNotFound {
		t.Fatalf("Marc, approve: %d", c)
	}
	if c := w.do("POST", path+"/refuse", url.Values{}, w.marc).Code; c != http.StatusNotFound {
		t.Fatalf("Marc, refuse: %d", c)
	}
	if body := w.do("GET", "/activity/requests", nil, w.marc).Body.String(); strings.Contains(body, r.ID) {
		t.Fatal("Marc sees the request in the list")
	}
	if c := w.do("GET", "/activity/requests/c-0000000000000000", nil, w.other).Code; c != http.StatusNotFound {
		t.Fatalf("unknown: %d", c)
	}
	// Lea loses ssh.declare.
	w.exec(`UPDATE groupe_droits SET retire_le = 1 WHERE groupe_id = 2 AND droit = 'ssh.declare'`)
	if c := w.do("GET", path, nil, w.user).Code; c != http.StatusNotFound {
		t.Fatalf("without ssh.declare, page: %d", c)
	}
	if c := w.do("POST", path+"/approve", url.Values{"elevation": {w.elevate(w.user)}}, w.user).Code; c != http.StatusNotFound {
		t.Fatalf("without ssh.declare, approve: %d", c)
	}
	if c := w.do("GET", "/activity/requests", nil, w.user).Code; c != http.StatusForbidden {
		t.Fatalf("without ssh.declare, list: %d", c)
	}
	if g, _ := Get(t.Context(), w.d, r.ID); g.Status != StatusPending {
		t.Fatalf("status %s", g.Status)
	}
}

// TestApproveUnderElevation: approving needs an elevation, refusing does
// not; an approved request runs, its page then shows the scrubbed output.
func TestApproveUnderElevation(t *testing.T) {
	w := newWeb(t)
	w.opener.replies["show running-config"] = []string{"hostname sw-core", "username admin password 0 " + testPassword}
	r := w.mustSubmit("show running-config", "conf t", "hostname sw-core-2", "end")
	path := "/activity/requests/" + r.ID
	if c := w.do("POST", path+"/approve", url.Values{}, w.other).Code; c != http.StatusForbidden {
		t.Fatalf("without elevation: %d", c)
	}
	if g, _ := Get(t.Context(), w.d, r.ID); g.Status != StatusPending || w.opener.opened() != 0 {
		t.Fatalf("approved without elevation: %s", g.Status)
	}
	res := w.do("POST", path+"/approve", url.Values{"elevation": {w.elevate(w.other)}}, w.other)
	if res.Code != http.StatusSeeOther || res.Header().Get("Location") != path {
		t.Fatalf("approve: %d %q", res.Code, res.Header().Get("Location"))
	}
	if g := w.final(r.ID); g.Status != StatusDone || g.DecidedBy != w.other {
		t.Fatalf("%+v", g)
	}
	body := w.do("GET", path, nil, w.user).Body.String()
	if !strings.Contains(body, "hostname sw-core") || strings.Contains(body, testPassword) || !strings.Contains(body, "Bruno") {
		t.Fatalf("page after the run:\n%s", body)
	}
	noHelpParagraph(t, "page after the run", body)

	r = w.mustSubmit("conf t", "end")
	path = "/activity/requests/" + r.ID
	if res := w.do("POST", path+"/refuse", url.Values{}, w.user); res.Code != http.StatusSeeOther {
		t.Fatalf("refuse: %d", res.Code)
	}
	if g, _ := Get(t.Context(), w.d, r.ID); g.Status != StatusRefused || g.DecidedBy != w.user {
		t.Fatalf("%+v", g)
	}
	if res := w.do("POST", path+"/refuse", url.Values{}, w.user); res.Code != http.StatusConflict {
		t.Fatalf("refuse twice: %d", res.Code)
	}
	if body := w.do("GET", path, nil, w.user).Body.String(); strings.Contains(body, path+"/approve") {
		t.Fatal("decision forms on a decided request")
	}
}

// TestRequestPageAcceptPrompts: the approval page says whether the
// device's prompts will be answered, and after the run which were, with
// what.
func TestRequestPageAcceptPrompts(t *testing.T) {
	w := newWeb(t)
	r := w.mustSubmit("conf t", "end")
	if body := w.do("GET", "/activity/requests/"+r.ID, nil, w.user).Body.String(); !strings.Contains(body, "Questions de l&#39;équipement") ||
		!strings.Contains(body, "Sans réponse") {
		t.Fatalf("without accept_prompts:\n%s", body)
	}
	w.opener.prompts["copy running-config startup-config"] = []aide.Prompt{{Text: "Destination filename [startup-config]?"}}
	r = w.submitAccepting("copy running-config startup-config")
	path := "/activity/requests/" + r.ID
	body := w.do("GET", path, nil, w.user).Body.String()
	if !strings.Contains(body, "Répondues : confirmations et valeurs par défaut") {
		t.Fatalf("with accept_prompts:\n%s", body)
	}
	noHelpParagraph(t, "page", body)
	if res := w.do("POST", path+"/approve", url.Values{"elevation": {w.elevate(w.user)}}, w.user); res.Code != http.StatusSeeOther {
		t.Fatalf("approve: %d %s", res.Code, res.Body)
	}
	w.final(r.ID)
	body = w.do("GET", path, nil, w.user).Body.String()
	if !strings.Contains(body, "Destination filename [startup-config]?") || !strings.Contains(body, "répondu : Enter") {
		t.Fatalf("after the run:\n%s", body)
	}
	noHelpParagraph(t, "page after the run", body)
}

// TestRequestPageExactCommands: scrubbing can hide the meaningful part of
// a line (alias exec key reload): without elevation the page marks each
// line holding a masked value; under elevation it shows the lines exactly
// as the AI typed them, journaled. The purpose is always scrubbed, and so
// are the journal and the stored lines.
func TestRequestPageExactCommands(t *testing.T) {
	w := newWeb(t)
	r, err := Submit(t.Context(), w.d, w.owner(), Submission{APIKeyID: w.key, SiteID: w.site, EquipmentID: w.equip,
		Commands: []string{"alias exec key reload", "show clock"}, Purpose: "set the password Purpose-Secret-9"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/activity/requests/" + r.ID
	body := w.do("GET", path, nil, w.user).Body.String()
	if !strings.Contains(body, "alias exec key ●●●●") || strings.Contains(body, "alias exec key reload") ||
		strings.Count(body, "Contient une valeur masquée") != 1 || !strings.Contains(body, `action="`+path+`/commands" data-elevation`) {
		t.Fatalf("page without elevation:\n%s", body)
	}
	if strings.Contains(body, "Purpose-Secret-9") {
		t.Fatal("purpose not scrubbed")
	}
	noHelpParagraph(t, "page", body)
	if c := w.do("POST", path+"/commands", url.Values{}, w.user).Code; c != http.StatusForbidden {
		t.Fatalf("exact commands without elevation: %d", c)
	}
	if c := w.do("POST", path+"/commands", url.Values{"elevation": {w.elevate(w.marc)}}, w.marc).Code; c != http.StatusNotFound {
		t.Fatalf("Marc: %d", c)
	}
	res := w.do("POST", path+"/commands", url.Values{"elevation": {w.elevate(w.user)}}, w.user)
	body = res.Body.String()
	if res.Code != http.StatusOK || !strings.Contains(body, "alias exec key reload") || strings.Contains(body, "Purpose-Secret-9") ||
		!strings.Contains(body, `action="`+path+`/approve" data-elevation`) {
		t.Fatalf("exact commands %d:\n%s", res.Code, body)
	}
	noHelpParagraph(t, "exact page", body)
	if j := w.journal(); !strings.Contains(j, "journal.cli_commands_shown") || strings.Contains(j, "alias exec key reload") || strings.Contains(j, "Purpose-Secret-9") {
		t.Fatalf("journal:\n%s", j)
	}
	if g, _ := Get(t.Context(), w.d, r.ID); g.CommandsShown[0] != "alias exec key ●●●●" || strings.Contains(g.Purpose, "Purpose-Secret-9") {
		t.Fatalf("stored %q %q", g.CommandsShown, g.Purpose)
	}
}
