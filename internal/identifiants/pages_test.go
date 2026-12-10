package identifiants

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
)

// apptestFr returns a context in French.
func apptestFr() context.Context { return i18n.AvecLangue(context.Background(), "fr") }

// hub mounts the routes behind the authentication middleware and opens a
// session (TOTP, without passkey) for each of the test users.
func hub(t *testing.T) (*app.Deps, http.Handler, map[int64]*http.Cookie) {
	t.Helper()
	d := preparer(t)
	mux := http.NewServeMux()
	Register(mux, d)
	cookies := map[int64]*http.Cookie{}
	for _, u := range []*app.Utilisateur{admin, lea, marcNord} {
		jeton := "session-" + strconv.FormatInt(u.ID, 10)
		if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
			store.HashJeton(jeton), u.ID, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		cookies[u.ID] = &http.Cookie{Name: "relais_session", Value: jeton}
	}
	return d, auth.Middleware(d, mux), cookies
}

// eleve returns a valid elevation token for the cookie's session.
func eleve(t *testing.T, d *app.Deps, c *http.Cookie) string {
	t.Helper()
	jeton := "elevation-" + c.Value
	if _, err := d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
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

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// globalArchive inserts a global credential as migration 730 leaves it:
// archived (archive_le), sealed values.
func globalArchive(t *testing.T, d *app.Deps, nom string) int64 {
	t.Helper()
	m, err := d.Cles.Sceller([]byte(mdpEssai))
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.DB.Exec(`INSERT INTO identifiants (nom, mdp, portee, cree_le, archive_le) VALUES (?, ?, 'global', 0, 1)`, nom, m)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestElevationExigee(t *testing.T) {
	d, h, c := hub(t)
	f := url.Values{"nom": {"Switchs Nord"}, "mdp": {mdpEssai}}
	if w := envoyer(h, "POST", "/sites/1/credentials/new", f, c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("sans élévation : code %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants`); n != 0 {
		t.Fatalf("%d identifiant(s) créé(s) sans élévation", n)
	}
	id := ajouter(t, d, Identifiant{Nom: "Nord", Portee: PorteeSite, SiteID: 1}, complet())
	chemin := "/sites/1/credentials/" + strconv.FormatInt(id, 10)
	if w := envoyer(h, "POST", chemin, url.Values{"nom": {"x"}}, c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("modification sans élévation : code %d", w.Code)
	}
	if w := envoyer(h, "POST", chemin+"/retire", url.Values{}, c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("retrait sans élévation : code %d", w.Code)
	}
}

func TestJamaisReaffiche(t *testing.T) {
	d, h, c := hub(t)
	j := eleve(t, d, c[admin.ID])
	// Posted portee and site are ignored: the target is the address's site.
	f := url.Values{"nom": {"Switchs Nord"}, "portee": {"global"}, "site": {"2"}, "utilisateur": {"admin"},
		"mdp": {mdpEssai}, "enable": {enableEssai}, "elevation": {j}}
	w := envoyer(h, "POST", "/sites/1/credentials/new", f, c[admin.ID])
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/credentials" {
		t.Fatalf("création : code %d %q\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	var id int64
	d.DB.QueryRow(`SELECT id FROM identifiants WHERE nom = 'Switchs Nord' AND portee = 'site' AND site_id = 1`).Scan(&id)
	if id == 0 {
		t.Fatal("identifiant non créé au site 1")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_created' AND detail = 'Switchs Nord'`); n != 1 {
		t.Errorf("journal : %d", n)
	}
	for _, chemin := range []string{"/sites/1/credentials", "/sites/1/credentials/" + strconv.FormatInt(id, 10)} {
		w := envoyer(h, "GET", chemin, nil, c[admin.ID])
		corps := w.Body.String()
		if w.Code != 200 || !strings.Contains(corps, "Switchs Nord") {
			t.Fatalf("%s : code %d\n%s", chemin, w.Code, corps)
		}
		if strings.Contains(corps, mdpEssai) || strings.Contains(corps, enableEssai) {
			t.Errorf("%s : secret réaffiché", chemin)
		}
		if !strings.Contains(corps, "Mot de passe enable") {
			t.Errorf("%s : types de valeurs absents", chemin)
		}
	}
	// An input error does not send back the typed secrets either.
	f.Set("nom", "")
	w = envoyer(h, "POST", "/sites/1/credentials/new", f, c[admin.ID])
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), mdpEssai) || strings.Contains(w.Body.String(), enableEssai) {
		t.Errorf("erreur : code %d, secret renvoyé : %v", w.Code, strings.Contains(w.Body.String(), mdpEssai))
	}
	// Modify: the name changes, the scope and the target stay.
	w = envoyer(h, "POST", "/sites/1/credentials/"+strconv.FormatInt(id, 10), url.Values{"nom": {"Switchs Nord 2"}, "portee": {"global"},
		"elevation": {j}}, c[admin.ID])
	if w.Code != http.StatusSeeOther {
		t.Fatalf("modification : code %d\n%s", w.Code, w.Body)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE id = ? AND nom = 'Switchs Nord 2' AND portee = 'site' AND site_id = 1`, id); n != 1 {
		t.Error("portée ou cible changée par la modification")
	}
}

// TestTechnicienSansSecrets: a technician of the site sees the names of
// their site's credentials (site scope, and boxes and ports of the site)
// and the defined value types, never a value; they neither create,
// modify nor remove anything.
func TestTechnicienSansSecrets(t *testing.T) {
	d, h, c := hub(t)
	nord := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	ajouter(t, d, Identifiant{Nom: "Switchs Est", Portee: PorteeSite, SiteID: 2}, complet())
	ajouter(t, d, Identifiant{Nom: "Routeur Est", Portee: PorteeBoitier, BoitierID: 5}, complet())
	ajouter(t, d, Identifiant{Nom: "Relais Nord", Portee: PorteeBoitier, BoitierID: 4}, complet())
	ajouter(t, d, Identifiant{Nom: "Cœur Nord", Portee: PorteePort, BoitierID: 4, Port: "console1"}, complet())
	globalArchive(t, d, "Accès global")

	w := envoyer(h, "GET", "/sites/1/credentials", nil, c[marcNord.ID])
	corps := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	for _, nom := range []string{"Switchs Nord", "Relais Nord", "Cœur Nord", `<span class="muted">Utilisateur</span><span class="mono" data-valeur="utilisateur">●●●●</span>`,
		`<span class="muted">Mot de passe enable</span><span class="mono" data-valeur="enable">●●●●</span>`} {
		if !strings.Contains(corps, nom) {
			t.Errorf("%s absent", nom)
		}
	}
	for _, nom := range []string{"Switchs Est", "Routeur Est", "Accès global", "/credentials/new", "/retire", mdpEssai, enableEssai} {
		if strings.Contains(corps, nom) {
			t.Errorf("%s visible par un technicien de Nord", nom)
		}
	}
	j := eleve(t, d, c[marcNord.ID])
	if w := envoyer(h, "POST", "/sites/1/credentials/new", url.Values{"nom": {"x"}, "elevation": {j}}, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien crée : code %d", w.Code)
	}
	chemin := "/sites/1/credentials/" + strconv.FormatInt(nord, 10)
	if w := envoyer(h, "GET", chemin, nil, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien ouvre la fiche : code %d", w.Code)
	}
	if w := envoyer(h, "POST", chemin, url.Values{"nom": {"x"}, "elevation": {j}}, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien modifie : code %d", w.Code)
	}
	if w := envoyer(h, "POST", chemin+"/retire", url.Values{"elevation": {j}}, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien retire : code %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE nom = 'x' OR retire_le IS NOT NULL`); n != 0 {
		t.Errorf("écriture d'un technicien : %d", n)
	}
}

// TestTechnicienAutreSite404: the page of a site the technician does not
// see answers 404, without saying anything about it; another site's
// secrets are not returned to them.
func TestTechnicienAutreSite404(t *testing.T) {
	d, h, c := hub(t)
	nord := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	est := ajouter(t, d, Identifiant{Nom: "Switchs Est", Portee: PorteeSite, SiteID: 2}, complet())
	for _, chemin := range []string{"/sites/2/credentials", "/sites/9/credentials"} {
		w := envoyer(h, "GET", chemin, nil, c[marcNord.ID])
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Switchs Est") {
			t.Errorf("%s : code %d", chemin, w.Code)
		}
	}
	// The admin: a credential of another site is not served under this site.
	if w := envoyer(h, "GET", "/sites/1/credentials/"+strconv.FormatInt(est, 10), nil, c[admin.ID]); w.Code != http.StatusNotFound {
		t.Errorf("identifiant d'Est sous Nord : code %d", w.Code)
	}
	ctx := context.Background()
	if _, err := Secrets(ctx, d, marcNord, est); err == nil {
		t.Error("secrets d'un autre site rendus")
	}
	if _, err := Secrets(ctx, d, marcNord, nord); err != nil {
		t.Errorf("secrets de son site : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_used'`); n != 1 {
		t.Errorf("refus journalisé comme usage : %d", n)
	}
}

// TestEcritureSiteInvisible404: a write (or the "nouveau" page) under a
// site that does not exist or that the user does not see answers 404,
// like the read, before any role or elevation check; nothing is written.
func TestEcritureSiteInvisible404(t *testing.T) {
	d, h, c := hub(t)
	est := ajouter(t, d, Identifiant{Nom: "Switchs Est", Portee: PorteeSite, SiteID: 2}, complet())
	cid := strconv.FormatInt(est, 10)
	for _, cas := range []struct {
		u               *app.Utilisateur
		methode, chemin string
	}{
		{marcNord, "POST", "/sites/2/credentials/new"},
		{marcNord, "POST", "/sites/2/credentials/" + cid},
		{marcNord, "POST", "/sites/2/credentials/" + cid + "/retire"},
		{marcNord, "POST", "/sites/2/credentials/" + cid + "/file"},
		{marcNord, "GET", "/sites/2/credentials/new"},
		{marcNord, "GET", "/sites/2/credentials/" + cid},
		{marcNord, "POST", "/sites/9/credentials/new"},
		{admin, "POST", "/sites/9/credentials/new"},
		{admin, "POST", "/sites/9/credentials/" + cid},
		{admin, "GET", "/sites/9/credentials/new"},
	} {
		w := envoyer(h, cas.methode, cas.chemin, url.Values{"nom": {"x"}, "mdp": {mdpEssai}}, c[cas.u.ID])
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Switchs Est") {
			t.Errorf("%s %s %s : code %d", cas.u.Nom, cas.methode, cas.chemin, w.Code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE nom = 'x'`); n != 0 {
		t.Fatalf("%d écriture(s)", n)
	}
	// Their own site: the role rule stays (403 for a technician).
	if w := envoyer(h, "POST", "/sites/1/credentials/new", url.Values{"nom": {"x"}}, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien, son site : code %d", w.Code)
	}
}

// TestCredentialsFerme: /credentials no longer lists anything, for
// anyone: 301 to /sites; the old sheet leads to the sheet in its site
// (for an old global: its first copy in a visible site), otherwise to
// /sites; a POST to an old address answers 404.
func TestCredentialsFerme(t *testing.T) {
	d, h, c := hub(t)
	nord := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	est := ajouter(t, d, Identifiant{Nom: "Switchs Est", Portee: PorteeSite, SiteID: 2}, complet())
	port := ajouter(t, d, Identifiant{Nom: "Cœur Nord", Portee: PorteePort, BoitierID: 4, Port: "console1"}, complet())
	g := globalArchive(t, d, "Accès global")
	copieEst, err := ranger(context.Background(), d, admin, g, 2)
	if err != nil {
		t.Fatal(err)
	}
	copieNord, err := ranger(context.Background(), d, admin, g, 1)
	if err != nil {
		t.Fatal(err)
	}
	ch := func(id int64) string { return strconv.FormatInt(id, 10) }
	for _, cas := range []struct {
		u       *app.Utilisateur
		chemin  string
		attendu string
	}{
		{admin, "/credentials", "/sites"},
		{marcNord, "/credentials", "/sites"},
		{admin, "/credentials/new", "/sites"},
		{admin, "/credentials/" + ch(nord) + "/edit", "/sites/1/credentials/" + ch(nord)},
		{admin, "/credentials/" + ch(port) + "/edit", "/sites/1/credentials/" + ch(port)},
		{admin, "/credentials/" + ch(g) + "/edit", "/sites/2/credentials/" + ch(copieEst)},
		{marcNord, "/credentials/" + ch(g) + "/edit", "/sites/1/credentials/" + ch(copieNord)},
		{marcNord, "/credentials/" + ch(est) + "/edit", "/sites"},
		{admin, "/credentials/9999/edit", "/sites"},
		{admin, "/credentials/x/edit", "/sites"},
	} {
		w := envoyer(h, "GET", cas.chemin, nil, c[cas.u.ID])
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != cas.attendu {
			t.Errorf("%s (%s) : %d %q, %q attendu", cas.chemin, cas.u.Nom, w.Code, w.Header().Get("Location"), cas.attendu)
		}
		if strings.Contains(w.Body.String(), "Switchs") {
			t.Errorf("%s : liste servie", cas.chemin)
		}
	}
	j := eleve(t, d, c[admin.ID])
	for _, chemin := range []string{"/credentials/new", "/credentials/" + ch(nord) + "/edit", "/credentials/" + ch(nord) + "/retire"} {
		if w := envoyer(h, "POST", chemin, url.Values{"nom": {"x"}, "portee": {"global"}, "elevation": {j}}, c[admin.ID]); w.Code != http.StatusNotFound {
			t.Errorf("POST %s : code %d", chemin, w.Code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE nom = 'x' OR retire_le IS NOT NULL`); n != 0 {
		t.Errorf("écriture par une ancienne adresse : %d", n)
	}
}

func TestRetrait(t *testing.T) {
	d, h, c := hub(t)
	id := ajouter(t, d, Identifiant{Nom: "Ancien", Portee: PorteeBoitier, BoitierID: 4}, complet())
	chemin := "/sites/1/credentials/" + strconv.FormatInt(id, 10)
	j := eleve(t, d, c[admin.ID])
	if w := envoyer(h, "POST", chemin+"/retire", url.Values{"elevation": {j}}, c[admin.ID]); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait : code %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE id = ? AND retire_le IS NOT NULL`, id); n != 1 {
		t.Fatal("ligne retirée absente ou sans retire_le")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_retired' AND detail = 'Ancien'`); n != 1 {
		t.Errorf("journal : %d", n)
	}
	if w := envoyer(h, "GET", "/sites/1/credentials", nil, c[admin.ID]); strings.Contains(w.Body.String(), "Ancien") {
		t.Error("identifiant retiré listé")
	}
	if opts, _ := Choisir(apptestFr(), d, admin, 4, ""); len(opts) != 0 {
		t.Errorf("identifiant retiré proposé : %v", opts)
	}
	if _, err := Secrets(context.Background(), d, admin, id); err == nil {
		t.Error("secrets d'un identifiant retiré rendus")
	}
	if w := envoyer(h, "GET", chemin, nil, c[admin.ID]); w.Code != http.StatusNotFound {
		t.Errorf("modifier un retiré : code %d", w.Code)
	}
}

// TestNavigationSites: a site's credential pages light up the "Sites"
// entry.
func TestNavigationSites(t *testing.T) {
	_, h, cookies := hub(t)
	for _, chemin := range []string{"/sites/1/credentials", "/sites/1/credentials/new"} {
		w := envoyer(h, "GET", chemin, nil, cookies[admin.ID])
		corps := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(corps, `class="on" href="/sites"`) {
			t.Errorf("%s : %d, navigation", chemin, w.Code)
		}
	}
}

// TestOngletIdentifiantsTechnicien: the Identifiants tab of the site's
// sheet shows the technician the name and the masked values (revealable,
// TestRevelerValeurs), without a link to a sheet, without a write button.
func TestOngletIdentifiantsTechnicien(t *testing.T) {
	d, h, c := hub(t)
	ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, map[string]string{agentproto.ChampUser: "admin", agentproto.ChampPass: mdpEssai})
	corps := envoyer(h, "GET", "/sites/1/credentials", nil, c[marcNord.ID]).Body.String()
	for _, m := range []string{`<h1>Clinique Nord</h1>`, `aria-current="page">Identifiants`, "<th>Valeurs</th>", `<span class="muted">Mot de passe</span><span class="mono" data-valeur="mdp">●●●●</span>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("%q absent", m)
		}
	}
	// The browser export (a read, TestBrowserExport) is the only elevated
	// form offered to the technician.
	lecture := strings.Replace(corps, `action="/sites/1/credentials/export" data-elevation>`, "", 1)
	for _, m := range []string{"Nouvel identifiant", "/sites/1/credentials/new", `href="/sites/1/credentials/`, "data-elevation>", "data-elevation ", mdpEssai, ">admin<"} {
		if strings.Contains(lecture, m) {
			t.Errorf("%q montré au technicien", m)
		}
	}
}

// TestOngletIdentifiantsAdmin: the admin creates and opens a credential's
// sheet in the site's sheet; Retirer and Enregistrer go through
// elevation; the defined values are masked.
func TestOngletIdentifiantsAdmin(t *testing.T) {
	d, h, c := hub(t)
	id := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	fiche := "/sites/1/credentials/" + strconv.FormatInt(id, 10)
	corps := envoyer(h, "GET", "/sites/1/credentials", nil, c[admin.ID]).Body.String()
	for _, m := range []string{`aria-current="page">Identifiants`, `href="/sites/1/credentials/new"`, `href="` + fiche + `"`, `data-href="` + fiche + `"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste : %q absent", m)
		}
	}
	corps = envoyer(h, "GET", fiche, nil, c[admin.ID]).Body.String()
	for _, m := range []string{`<h1>Clinique Nord</h1>`, `aria-current="page">Identifiants`, `href="/sites/1/credentials">Identifiants</a> /</span><span class="tape">Switchs Nord</span>`,
		`action="` + fiche + `/retire" data-elevation`, `action="` + fiche + `" data-elevation`, `placeholder="●●●●"`, "Annuler"} {
		if !strings.Contains(corps, m) {
			t.Errorf("fiche : %q absent", m)
		}
	}
	if strings.Contains(corps, mdpEssai) || strings.Contains(corps, enableEssai) {
		t.Error("secret affiché")
	}
	corps = envoyer(h, "GET", "/sites/1/credentials/new", nil, c[admin.ID]).Body.String()
	if !strings.Contains(corps, "Nouvel identifiant") || strings.Contains(corps, "/retire") || !strings.Contains(corps, `aria-current="page">Identifiants`) {
		t.Errorf("nouveau :\n%s", corps)
	}
}
