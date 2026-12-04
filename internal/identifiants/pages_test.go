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

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
)

// apptestFr rend un contexte en français.
func apptestFr() context.Context { return i18n.AvecLangue(context.Background(), "fr") }

// hub monte les routes derrière le middleware d'authentification et ouvre
// une session (TOTP, sans passkey) pour chacun des utilisateurs d'essai.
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

// eleve rend un jeton d'élévation valide pour la session du cookie.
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

func TestElevationExigee(t *testing.T) {
	d, h, c := hub(t)
	f := url.Values{"nom": {"Global"}, "portee": {"global"}, "mdp": {mdpEssai}}
	if w := envoyer(h, "POST", "/credentials/new", f, c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("sans élévation : code %d", w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants`); n != 0 {
		t.Fatalf("%d identifiant(s) créé(s) sans élévation", n)
	}
	id := ajouter(t, d, Identifiant{Nom: "Global", Portee: PorteeGlobal}, complet())
	chemin := "/credentials/" + strconv.FormatInt(id, 10)
	if w := envoyer(h, "POST", chemin+"/edit", url.Values{"nom": {"x"}, "portee": {"global"}}, c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("modification sans élévation : code %d", w.Code)
	}
	if w := envoyer(h, "POST", chemin+"/retire", url.Values{}, c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("retrait sans élévation : code %d", w.Code)
	}
}

func TestJamaisReaffiche(t *testing.T) {
	d, h, c := hub(t)
	j := eleve(t, d, c[admin.ID])
	f := url.Values{"nom": {"Switchs Nord"}, "portee": {"site"}, "site": {"1"}, "utilisateur": {"admin"},
		"mdp": {mdpEssai}, "enable": {enableEssai}, "elevation": {j}}
	w := envoyer(h, "POST", "/credentials/new", f, c[admin.ID])
	if w.Code != http.StatusSeeOther {
		t.Fatalf("création : code %d\n%s", w.Code, w.Body)
	}
	var id int64
	d.DB.QueryRow(`SELECT id FROM identifiants WHERE nom = 'Switchs Nord' AND portee = 'site' AND site_id = 1`).Scan(&id)
	if id == 0 {
		t.Fatal("identifiant non créé")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_created' AND detail = 'Switchs Nord'`); n != 1 {
		t.Errorf("journal : %d", n)
	}
	for _, chemin := range []string{"/credentials", "/credentials/" + strconv.FormatInt(id, 10) + "/edit"} {
		w := envoyer(h, "GET", chemin, nil, c[admin.ID])
		corps := w.Body.String()
		if w.Code != 200 || !strings.Contains(corps, "Switchs Nord") {
			t.Fatalf("%s : code %d\n%s", chemin, w.Code, corps)
		}
		if strings.Contains(corps, mdpEssai) || strings.Contains(corps, enableEssai) {
			t.Errorf("%s : secret réaffiché", chemin)
		}
		if !strings.Contains(corps, "défini") {
			t.Errorf("%s : « défini » absent", chemin)
		}
	}
	// Une erreur de saisie ne renvoie pas non plus les secrets tapés.
	f.Set("nom", "")
	w = envoyer(h, "POST", "/credentials/new", f, c[admin.ID])
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), mdpEssai) || strings.Contains(w.Body.String(), enableEssai) {
		t.Errorf("erreur : code %d, secret renvoyé : %v", w.Code, strings.Contains(w.Body.String(), mdpEssai))
	}
}

func TestTechnicienAutreSite(t *testing.T) {
	d, h, c := hub(t)
	ajouter(t, d, Identifiant{Nom: "Accès global", Portee: PorteeGlobal}, complet())
	nord := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())
	est := ajouter(t, d, Identifiant{Nom: "Switchs Est", Portee: PorteeSite, SiteID: 2}, complet())
	ajouter(t, d, Identifiant{Nom: "Routeur Est", Portee: PorteeBoitier, BoitierID: 5}, complet())
	ajouter(t, d, Identifiant{Nom: "Cœur Nord", Portee: PorteePort, BoitierID: 4, Port: "console1"}, complet())

	w := envoyer(h, "GET", "/credentials", nil, c[marcNord.ID])
	corps := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	for _, nom := range []string{"Accès global", "Switchs Nord", "Cœur Nord"} {
		if !strings.Contains(corps, nom) {
			t.Errorf("%s absent", nom)
		}
	}
	for _, nom := range []string{"Switchs Est", "Routeur Est", "/credentials/new", "/edit"} {
		if strings.Contains(corps, nom) {
			t.Errorf("%s visible par un technicien de Nord", nom)
		}
	}
	j := eleve(t, d, c[marcNord.ID])
	if w := envoyer(h, "POST", "/credentials/new", url.Values{"nom": {"x"}, "portee": {"global"}, "elevation": {j}}, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien crée : code %d", w.Code)
	}
	if w := envoyer(h, "GET", "/credentials/"+strconv.FormatInt(nord, 10)+"/edit", nil, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien modifie : code %d", w.Code)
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

func TestRetrait(t *testing.T) {
	d, h, c := hub(t)
	id := ajouter(t, d, Identifiant{Nom: "Ancien", Portee: PorteeBoitier, BoitierID: 4}, complet())
	chemin := "/credentials/" + strconv.FormatInt(id, 10)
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
	if w := envoyer(h, "GET", "/credentials", nil, c[admin.ID]); strings.Contains(w.Body.String(), "Ancien") {
		t.Error("identifiant retiré listé")
	}
	if opts, _ := Choisir(apptestFr(), d, admin, 4, ""); len(opts) != 0 {
		t.Errorf("identifiant retiré proposé : %v", opts)
	}
	if _, err := Secrets(context.Background(), d, admin, id); err == nil {
		t.Error("secrets d'un identifiant retiré rendus")
	}
	if w := envoyer(h, "GET", chemin+"/edit", nil, c[admin.ID]); w.Code != http.StatusNotFound {
		t.Errorf("modifier un retiré : code %d", w.Code)
	}
}

// TestNavigationReglages : les pages /credentials sont un onglet des
// réglages : l'entrée « Réglages » est allumée, pas « Scripts ».
func TestNavigationReglages(t *testing.T) {
	_, h, cookies := hub(t)
	for _, chemin := range []string{"/credentials", "/credentials/new"} {
		w := envoyer(h, "GET", chemin, nil, cookies[admin.ID])
		corps := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(corps, `class="on" href="/settings"`) || strings.Contains(corps, `class="on" href="/scripts"`) {
			t.Errorf("%s : %d, navigation %q", chemin, w.Code, corps[strings.Index(corps, "<nav"):min(len(corps), strings.Index(corps, "<nav")+900)])
		}
		if !strings.Contains(corps, `class="on" href="/credentials"`) {
			t.Errorf("%s : onglet Identifiants non allumé", chemin)
		}
	}
}
